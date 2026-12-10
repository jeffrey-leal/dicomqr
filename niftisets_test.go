package main

import (
	"strings"
	"testing"
)

// The cases are dicomhdr-java's SliceSpacingTest and SeriesSetsTest, ported so
// the two applications give the same verdict on the same stack. The messages
// differ by design: dicomhdr-java's end by pointing at its Stack view, these
// complete a sentence the NIfTI plan begins with the series' name.

// spacingPositions builds positions from intervals, starting anywhere.
func spacingPositions(intervals ...float64) []float64 {
	z := []float64{-412.5}
	for _, d := range intervals {
		z = append(z, z[len(z)-1]+d)
	}
	return z
}

func evenIntervals(n int, mm float64) []float64 {
	d := make([]float64, n)
	for i := range d {
		d[i] = mm
	}
	return d
}

func TestSliceSpacingEvenInAnyOrder(t *testing.T) {
	z := spacingPositions(evenIntervals(99, 3)...)
	for i := 0; i < len(z)/2; i += 2 {
		z[i], z[len(z)-1-i] = z[len(z)-1-i], z[i]
	}
	s := sliceSpacingOf(z)
	if s.refusal != "" || s.note != "" {
		t.Fatalf("even stack judged uneven: %+v", s)
	}
	if s.medianMM != 3 {
		t.Errorf("median = %v, want 3", s.medianMM)
	}
}

func TestSliceSpacingJitterWithinOnePercentIsEven(t *testing.T) {
	d := evenIntervals(60, 2)
	d[10], d[40] = 2.015, 1.985 // positions written to two decimals
	if s := sliceSpacingOf(spacingPositions(d...)); s.refusal != "" || s.note != "" {
		t.Fatalf("jitter judged uneven: %+v", s)
	}
}

func TestSliceSpacingMissingSlicesRefused(t *testing.T) {
	// The survey's CT: 101 images at 3 mm, one interval of 12 mm.
	d := evenIntervals(100, 3)
	d[57] = 12
	s := sliceSpacingOf(spacingPositions(d...))
	want := "it has 3 slices missing (in one place, where the spacing is otherwise 3.00 mm)"
	if s.refusal != want {
		t.Fatalf("refusal = %q, want %q", s.refusal, want)
	}
	if diff := s.meanMM - 3.09; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("mean = %v, want 3.09", s.meanMM)
	}

	// The survey's MR: 28 images at 6 mm, six intervals of 12 mm.
	d = evenIntervals(27, 6)
	for i := 2; i < 24; i += 4 {
		d[i] = 12
	}
	s = sliceSpacingOf(spacingPositions(d...))
	if !strings.HasPrefix(s.refusal, "it has 6 slices missing (in 6 places, where the spacing is otherwise 6.00 mm)") {
		t.Errorf("refusal = %q", s.refusal)
	}

	// One slice of 400: volumes move 0.25 %, but the gap is still a gap.
	d = evenIntervals(399, 1)
	d[200] = 2
	s = sliceSpacingOf(spacingPositions(d...))
	if !strings.HasPrefix(s.refusal, "it has a slice missing (in one place") {
		t.Errorf("refusal = %q", s.refusal)
	}
}

func TestSliceSpacingComposedSeriesNoted(t *testing.T) {
	d := evenIntervals(75, 5)
	d[37] = 3.4
	s := sliceSpacingOf(spacingPositions(d...))
	if s.refusal != "" {
		t.Fatalf("refused: %s", s.refusal)
	}
	want := "Uneven slice spacing: 1 of 75 intervals is not 5.00 mm (3.40 mm). The file has one spacing, the mean, so volumes in it are off by about 0.4 %."
	if s.note != want {
		t.Errorf("note = %q, want %q", s.note, want)
	}

	d[37] = 8.385 // 1.68 slices: nothing whole missing, volumes 0.90 % large
	s = sliceSpacingOf(spacingPositions(d...))
	if s.refusal != "" || !strings.HasSuffix(s.note, "are off by about 0.9 %.") {
		t.Errorf("got %+v", s)
	}
}

func TestSliceSpacingUnevenBeyondOnePercentRefused(t *testing.T) {
	var d []float64
	for range 40 {
		d = append(d, 5)
	}
	for range 10 {
		d = append(d, 2.5)
	}
	s := sliceSpacingOf(spacingPositions(d...))
	want := "its slice spacing is uneven (2.50 to 5.00 mm), which would put volumes off by about 10 %"
	if s.refusal != want {
		t.Errorf("refusal = %q, want %q", s.refusal, want)
	}
}

func TestSliceSpacingTooFewOrRepeatedHasNothingToJudge(t *testing.T) {
	for _, z := range [][]float64{nil, {0, 5}, {0, 0, 5, 5, 10, 10}} {
		if s := sliceSpacingOf(z); s.refusal != "" || s.note != "" {
			t.Errorf("%v: %+v", z, s)
		}
	}
}

// ── Series sets ───────────────────────────────────────────────────────────────

const setSliceMM = 6.0

func ptrF(v float64) *float64 { return &v }
func ptrI(v int) *int         { return &v }

// setTestEntry is one file; nils mean "tag absent".
func setTestEntry(posIndex, instance int, b *float64, seq string, echo *int, te *float64, acq *int) setEntry {
	mm := -112.6 + float64(posIndex)*setSliceMM
	return setEntry{position: quantizePosition(mm), sortable: mm, instance: instance,
		bValue: b, seqName: seq, echo: echo, echoTimeMs: te, acq: acq}
}

// diffusionSeries is the Siemens layout: set-major numbering, told apart only
// by SequenceName.
func diffusionSeries(slices int) []setEntry {
	names := []string{"*ep_b50t", "*ep_b800t"}
	var out []setEntry
	for set := 0; set < 2; set++ {
		for i := 0; i < slices; i++ {
			out = append(out, setTestEntry(i, set*slices+i+1, nil, names[set], ptrI(1), ptrF(68), ptrI(1)))
		}
	}
	return out
}

func TestSeriesSetsSplitsDiffusionBySequenceName(t *testing.T) {
	entries := diffusionSeries(50)
	s := seriesSetsSplit(entries)
	if s == nil {
		t.Fatal("100 files at 50 positions is a two-set series")
	}
	if s.caption != "Sequence" || len(s.sets) != 2 {
		t.Fatalf("caption %q, %d sets", s.caption, len(s.sets))
	}
	if s.labels[0] != "b = 50 (*ep_b50t)" || s.labels[1] != "b = 800 (*ep_b800t)" {
		t.Errorf("labels %q", s.labels)
	}
	if s.suffixes[0] != "_b50" || s.suffixes[1] != "_b800" {
		t.Errorf("suffixes %q", s.suffixes)
	}
	// Each set ordered by position, covering each once; set-major numbering
	// means position order is instance order within a set.
	for set := 0; set < 2; set++ {
		if len(s.sets[set]) != 50 {
			t.Fatalf("set %d has %d", set, len(s.sets[set]))
		}
		for i, idx := range s.sets[set] {
			if entries[idx].instance != set*50+i+1 {
				t.Fatalf("set %d slice %d is instance %d", set, i, entries[idx].instance)
			}
		}
	}
}

func TestSeriesSetsOrdinaryAndRaggedAreNotSplit(t *testing.T) {
	var plain []setEntry
	for i := 0; i < 50; i++ {
		plain = append(plain, setTestEntry(i, i+1, nil, "*tse2d1", ptrI(1), ptrF(90), ptrI(1)))
	}
	if seriesSetsSplit(plain) != nil {
		t.Error("an ordinary series was split")
	}
	ragged := diffusionSeries(50)[1:]
	if seriesSetsSplit(ragged) != nil {
		t.Error("a ragged series was split")
	}
}

func TestSeriesSetsDiscriminatorPriority(t *testing.T) {
	// The standard b-value wins over sequence name.
	var e []setEntry
	for set := 0; set < 2; set++ {
		for i := 0; i < 10; i++ {
			e = append(e, setTestEntry(i, set*10+i+1, ptrF(float64(set*1000)), "*ep_bXt", ptrI(1), ptrF(68), ptrI(1)))
		}
	}
	s := seriesSetsSplit(e)
	if s == nil || s.caption != "b-value" || s.labels[0] != "b = 0" || s.labels[1] != "b = 1000" || s.suffixes[1] != "_b1000" {
		t.Errorf("b-value split: %+v", s)
	}

	// Multi-echo: dcm2niix's _e1/_e2 names.
	e = nil
	te := []float64{12, 80}
	for echo := 0; echo < 2; echo++ {
		for i := 0; i < 10; i++ {
			e = append(e, setTestEntry(i, echo*10+i+1, nil, "*se2d1", ptrI(echo+1), ptrF(te[echo]), ptrI(1)))
		}
	}
	s = seriesSetsSplit(e)
	if s == nil || s.caption != "Echo" || s.labels[0] != "Echo 1 (TE 12 ms)" || !strings.HasPrefix(s.labels[1], "Echo 2") ||
		s.suffixes[0] != "_e1" || s.suffixes[1] != "_e2" {
		t.Errorf("echo split: %+v", s)
	}

	// Repeated acquisitions.
	e = nil
	for acq := 1; acq <= 3; acq++ {
		for i := 0; i < 8; i++ {
			e = append(e, setTestEntry(i, (acq-1)*8+i+1, nil, "*tse2d1", ptrI(1), ptrF(90), ptrI(acq)))
		}
	}
	s = seriesSetsSplit(e)
	if s == nil || len(s.sets) != 3 || s.caption != "Acquisition" || s.labels[2] != "Acquisition 3" || s.suffixes[0] != "_a1" {
		t.Errorf("acquisition split: %+v", s)
	}

	// Nothing but the numbering.
	e = nil
	for set := 0; set < 2; set++ {
		for i := 0; i < 10; i++ {
			e = append(e, setTestEntry(i, set*10+i+1, nil, "", nil, nil, nil))
		}
	}
	s = seriesSetsSplit(e)
	if s == nil || s.caption != "Set" || s.labels[1] != "Set 2" || s.suffixes[1] != "_set2" {
		t.Errorf("instance-block split: %+v", s)
	}

	// Slice-major numbering with no discriminator: instance blocks would cut
	// the series in half spatially, so there is nothing honest to return.
	e = nil
	n := 0
	for i := 0; i < 10; i++ {
		for set := 0; set < 2; set++ {
			n++
			e = append(e, setTestEntry(i, n, nil, "", nil, nil, nil))
		}
	}
	if seriesSetsSplit(e) != nil {
		t.Error("slice-major numbering with nothing to tell the sets apart was split")
	}
}

func taggedEntry(posIndex, instance int, b *float64, gradient, imageType string) setEntry {
	mm := -112.6 + float64(posIndex)*setSliceMM
	return setEntry{position: quantizePosition(mm), sortable: mm, instance: instance,
		bValue: b, gradient: gradient, acq: ptrI(1), imageType: imageType}
}

func TestSeriesSetsDiffusionDirections(t *testing.T) {
	// Philips: b = 0, then b = 1000 along three directions and the trace,
	// numbered slice-major.
	dirs := []string{"", "-1.00, 0.02, 0.00", "0.00, 0.00, 1.00", "-0.02, -1.00, 0.02", ""}
	b := []float64{0, 1000, 1000, 1000, 1000}
	var e []setEntry
	n := 0
	for i := 0; i < 35; i++ {
		for set := 0; set < 5; set++ {
			n++
			e = append(e, taggedEntry(i, n, ptrF(b[set]), dirs[set], `ORIGINAL\PRIMARY\M_SE\M\SE`))
		}
	}
	s := seriesSetsSplit(e)
	if s == nil || len(s.sets) != 5 {
		t.Fatalf("five sets over 35 positions: %+v", s)
	}
	if s.caption != "b-value" || s.labels[0] != "b = 0" || s.labels[1] != "b = 1000 (-1.00, 0.02, 0.00)" || s.labels[4] != "b = 1000" {
		t.Errorf("labels %q", s.labels)
	}
	if s.suffixes[1] != "_b1000_dir2" || s.suffixes[4] != "_b1000" {
		t.Errorf("suffixes %q", s.suffixes)
	}
	for _, set := range s.sets {
		if len(set) != 35 {
			t.Errorf("set of %d", len(set))
		}
	}
}

func TestDiffusionGradientText(t *testing.T) {
	if got := diffusionGradientText([]float64{-0.0172722432762, -0.9996129274368, 0.02180990949273}); got != "-0.02, -1.00, 0.02" {
		t.Errorf("got %q", got)
	}
	if got := diffusionGradientText([]float64{-0.0001, 0, 1}); got != "0.00, 0.00, 1.00" {
		t.Errorf("a rounded zero must carry no minus sign: %q", got)
	}
	for _, g := range [][]float64{{0, 0, 0}, nil, {1, 0}} {
		if got := diffusionGradientText(g); got != "" {
			t.Errorf("%v: %q", g, got)
		}
	}
}

func TestSeriesSetsImageType(t *testing.T) {
	var e []setEntry
	n := 0
	for i := 0; i < 165; i++ {
		n++
		e = append(e, taggedEntry(i, n, nil, "", `ORIGINAL\PRIMARY\SW_M_FFE\SW_M\FFE`))
		n++
		e = append(e, taggedEntry(i, n, nil, "", `ORIGINAL\PRIMARY\SW_P_FFE\SW_P\FFE`))
	}
	s := seriesSetsSplit(e)
	if s == nil || s.caption != "Image type" || s.labels[0] != "SW_M_FFE" || s.labels[1] != "SW_P_FFE" ||
		s.suffixes[1] != "_SW_P_FFE" || len(s.sets[1]) != 165 {
		t.Errorf("image-type split: %+v", s)
	}

	// The acquisition number still wins over image type.
	e = nil
	n = 0
	for set := 0; set < 2; set++ {
		for i := 0; i < 10; i++ {
			n++
			it := `ORIGINAL\PRIMARY\M`
			if set == 1 {
				it = `ORIGINAL\PRIMARY\P`
			}
			mm := float64(i) * setSliceMM
			e = append(e, setEntry{position: quantizePosition(mm), sortable: mm, instance: n, acq: ptrI(set + 1), imageType: it})
		}
	}
	if s := seriesSetsSplit(e); s == nil || s.caption != "Acquisition" {
		t.Errorf("got %+v", s)
	}
}

func TestSeriesSetsExamine(t *testing.T) {
	var plain []setEntry
	for i := 0; i < 3; i++ {
		plain = append(plain, setTestEntry(i, i+1, nil, "", nil, nil, nil))
	}
	if s, r := seriesSetsExamine(plain); s != nil || r != "" {
		t.Errorf("ordinary: %+v %q", s, r)
	}
	if s, r := seriesSetsExamine(diffusionSeries(50)); s == nil || r != "" {
		t.Errorf("divisible: %+v %q", s, r)
	}

	// A contrast-bolus monitor: one position, again and again.
	var bolus []setEntry
	for i := 0; i < 8; i++ {
		bolus = append(bolus, setTestEntry(0, i+1, nil, "", nil, nil, ptrI(i+1)))
	}
	if _, r := seriesSetsExamine(bolus); r != "its 8 images are all at one slice position: a series in time, not a volume" {
		t.Errorf("bolus: %q", r)
	}

	var equal []setEntry
	n := 0
	for i := 0; i < 10; i++ {
		for set := 0; set < 2; set++ {
			n++
			equal = append(equal, setTestEntry(i, n, nil, "", nil, nil, nil))
		}
	}
	if _, r := seriesSetsExamine(equal); r != "it has 20 images at 10 slice positions, 2 at each, and nothing in its headers tells the sets apart" {
		t.Errorf("equal repetition: %q", r)
	}

	var stray []setEntry
	for i := 0; i < 30; i++ {
		stray = append(stray, setTestEntry(i, i+1, nil, "", nil, nil, nil))
	}
	stray = append(stray, setTestEntry(12, 31, nil, "", nil, nil, nil))
	if _, r := seriesSetsExamine(stray); r != "it has 31 images at 30 slice positions, 1 of which holds more than one image" {
		t.Errorf("stray: %q", r)
	}

	three := []setEntry{
		setTestEntry(0, 1, nil, "", nil, nil, nil),
		setTestEntry(0, 2, nil, "", nil, nil, nil),
		setTestEntry(1, 3, nil, "", nil, nil, nil),
	}
	if _, r := seriesSetsExamine(three); r == "" {
		t.Error("three images with a repeat must be refused, though too few to split")
	}

	short := []setEntry{
		setTestEntry(0, 1, nil, "*ep_b50t", ptrI(1), ptrF(68), ptrI(1)),
		setTestEntry(0, 2, nil, "*ep_b800t", ptrI(1), ptrF(68), ptrI(1)),
	}
	if seriesSetsSplit(short) != nil {
		t.Error("one position is not a volume")
	}
}
