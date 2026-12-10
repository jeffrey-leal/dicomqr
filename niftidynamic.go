package main

// Four-dimensional NIfTI files (user decisions 2026-12-10): a dynamic PET
// series becomes one file whose fourth dimension is time, and a diffusion
// series whose images carry the standard b-value and gradient direction
// (0018,9087 / 0018,9089) becomes one file of its b = 0 and directional
// volumes, with FSL's .bval and .bvec beside it. Everything else that holds
// several co-located sets stays one 3-D file per set (niftisets.go).
//
// A dynamic PET series is divided into time frames before set detection, as
// dicomhdr-java's DynamicSeries does: its frames repeat every slice position by
// design, and the set rules would otherwise see a series to split or refuse.
// Which tag distinguishes the frames varies by scanner, so the grouping keys
// are tried in turn and the first that forms a clean grid — Number of Time
// Slices frames, each of Number of Slices images, all at the same positions —
// wins. Image Index comes first: the standard defines it for a dynamic PET
// series as (time frame − 1) × Number of Slices + slice, and it is the only key
// that groups a multi-pass whole-body dynamic, whose Acquisition Time and Frame
// Reference Time change from bed position to bed position within one frame.
// A series whose frames are not all present and complete is refused, with which
// are missing or short: converting the rest would be a file that looks
// complete and is not.

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// niftiFrameTiming is one time frame's timing for the sidecar, in seconds;
// NaN where the headers do not say.
type niftiFrameTiming struct {
	start   float64 // Acquisition Time − Series Time
	dur     float64 // Actual Frame Duration
	ref     float64 // Frame Reference Time
	decay   float64 // Decay Factor
	scatter float64 // Scatter Fraction Factor
}

// isDynamicPET reports whether a stack is a dynamic PET series: one stating
// more than one time frame and how many slices each holds.
func isDynamicPET(files []*niftiFile) bool {
	f := files[0]
	return f.modality == "PT" && f.timeSlices > 1 && f.nSlices > 0
}

// petFrameKey is one way to tell a dynamic series' time frames apart; ok is
// false for a file the key does not apply to.
type petFrameKey func(f *niftiFile, nSlices int) (key float64, ok bool)

var petFrameKeys = []petFrameKey{
	func(f *niftiFile, n int) (float64, bool) { // Image Index (0054,1330)
		return float64((f.imageIndex - 1) / n), f.imageIndex > 0
	},
	func(f *niftiFile, _ int) (float64, bool) { // Acquisition Time
		return sinceSeriesStart(f.acqSec, f.seriesSec), !math.IsNaN(f.acqSec)
	},
	func(f *niftiFile, _ int) (float64, bool) { // Temporal Position Identifier
		if f.setTags.temporal == nil {
			return 0, false
		}
		return float64(*f.setTags.temporal), true
	},
	func(f *niftiFile, _ int) (float64, bool) { // Frame Reference Time
		return f.frameRefMs, !math.IsNaN(f.frameRefMs)
	},
	func(f *niftiFile, n int) (float64, bool) { // place in the numbering
		return float64((f.instance - 1) / n), f.instance > 0
	},
}

// sinceSeriesStart is a time of day as seconds after the series began,
// across midnight; the time itself when the series start is unknown.
func sinceSeriesStart(sec, seriesSec float64) float64 {
	if math.IsNaN(seriesSec) {
		return sec
	}
	d := sec - seriesSec
	if d < -43200 {
		d += 86400
	}
	return d
}

// petTimeFrames divides a dynamic PET stack into its time frames, in time
// order, each sorted along nHat; or says why it cannot be.
func petTimeFrames(files []*niftiFile, nHat vec3) ([][]*niftiFile, string) {
	nTime, nSlices := files[0].timeSlices, files[0].nSlices
	for _, key := range petFrameKeys {
		if frames := framesByKey(files, key, nSlices); frames != nil && cleanFrameGrid(frames, nTime, nSlices, nHat) {
			return frames, ""
		}
	}
	return nil, frameGapReason(files, nTime, nSlices)
}

// framesByKey groups files by key, ascending; nil when the key does not apply
// to every file.
func framesByKey(files []*niftiFile, key petFrameKey, nSlices int) [][]*niftiFile {
	by := map[float64][]*niftiFile{}
	for _, f := range files {
		k, ok := key(f, nSlices)
		if !ok {
			return nil
		}
		by[k] = append(by[k], f)
	}
	keys := make([]float64, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Float64s(keys)
	out := make([][]*niftiFile, len(keys))
	for i, k := range keys {
		out[i] = by[k]
	}
	return out
}

// cleanFrameGrid reports whether frames are nTime frames of nSlices images,
// one at each position, every frame at the same positions.
func cleanFrameGrid(frames [][]*niftiFile, nTime, nSlices int, nHat vec3) bool {
	if len(frames) != nTime {
		return false
	}
	var first map[int64]bool
	for _, fr := range frames {
		if len(fr) != nSlices {
			return false
		}
		at := make(map[int64]bool, len(fr))
		for _, f := range fr {
			at[quantizePosition(f.ipp.dot(nHat))] = true
		}
		if len(at) != nSlices {
			return false
		}
		if first == nil {
			first = at
			continue
		}
		for p := range at {
			if !first[p] {
				return false
			}
		}
	}
	return true
}

// frameGapReason says what is wrong with a dynamic series no key divides
// cleanly, in the frame numbering the standard defines (Image Index) when the
// files carry it.
func frameGapReason(files []*niftiFile, nTime, nSlices int) string {
	frames := framesByKey(files, petFrameKeys[0], nSlices)
	if frames == nil {
		return fmt.Sprintf("its %d images do not divide into the %d time frames of %d slices it states",
			len(files), nTime, nSlices)
	}
	present := map[int]int{} // frame number (1-based) → images
	for _, f := range files {
		present[(f.imageIndex-1)/nSlices+1]++
	}
	var missing, extra []int
	var short []string
	for t := 1; t <= nTime; t++ {
		switch n := present[t]; {
		case n == 0:
			missing = append(missing, t)
		case n != nSlices:
			short = append(short, fmt.Sprintf("frame %d has %d of its %d slices", t, n, nSlices))
		}
	}
	for t := range present {
		if t < 1 || t > nTime {
			extra = append(extra, t)
		}
	}
	var parts []string
	if len(missing) > 0 {
		verb := "are"
		if len(missing) == 1 {
			verb = "is"
		}
		parts = append(parts, fmt.Sprintf("%s %s missing", frameList(missing), verb))
	}
	if len(short) > 3 {
		short = append(short[:3], fmt.Sprintf("%d more are incomplete", len(short)-3))
	}
	parts = append(parts, short...)
	if len(extra) > 0 {
		parts = append(parts, fmt.Sprintf("its images also number %s, beyond those", frameList(extra)))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("its %d time frames do not all cover the same slice positions", nTime)
	}
	return fmt.Sprintf("it states %d time frames of %d slices, but %s", nTime, nSlices, joinClauses(parts))
}

// frameList names frame numbers, runs as ranges: "frame 3", "frames 1–8",
// "frames 2, 5 and 9–11".
func frameList(ts []int) string {
	sort.Ints(ts)
	var runs []string
	for i := 0; i < len(ts); {
		j := i
		for j+1 < len(ts) && ts[j+1] == ts[j]+1 {
			j++
		}
		if j > i {
			runs = append(runs, fmt.Sprintf("%d–%d", ts[i], ts[j]))
		} else {
			runs = append(runs, strconv.Itoa(ts[i]))
		}
		i = j + 1
	}
	if len(ts) == 1 {
		return "frame " + runs[0]
	}
	return "frames " + joinClauses(runs)
}

// joinClauses joins with commas and a final "and".
func joinClauses(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// buildVolumeSeries makes one 4-D volume of groups, each a 3-D volume's
// images at the same positions: the first is judged and laid out as any
// stack, the rest must match it slice for slice, and the voxel type is chosen
// over all of them — a rescale that differs between groups makes it float32.
func buildVolumeSeries(groups [][]*niftiFile, nHat vec3) (*niftiVolume, string) {
	f0 := groups[0][0]
	refs := func(files []*niftiFile) []niftiSliceRef {
		out := make([]niftiSliceRef, len(files))
		for i, f := range files {
			out[i] = sliceRefFor(f, 0, f.ipp, nHat)
		}
		return out
	}
	v, why := layoutNiftiVolume(f0, refs(groups[0]), nHat)
	if why != "" {
		return nil, why
	}
	nz := len(v.slices)
	all := make([]niftiSliceRef, 0, nz*len(groups))
	all = append(all, v.slices...)
	for _, g := range groups[1:] {
		s := refs(g)
		sort.SliceStable(s, func(a, b int) bool { return s[a].proj < s[b].proj })
		if len(s) != nz {
			return nil, "its volumes do not all cover the same slices"
		}
		for z := range s {
			if quantizePosition(s[z].proj) != quantizePosition(v.slices[z].proj) {
				return nil, "its volumes do not all cover the same slices"
			}
		}
		all = append(all, s...)
	}
	v.slices = all
	v.nt = len(groups)
	setNiftiDatatype(v, f0)
	return v, ""
}

// ── Diffusion ─────────────────────────────────────────────────────────────────

// diffusionSplit picks, from sets told apart by b-value, the ones that go into
// one 4-D diffusion file — the b = 0 volumes and every volume with a gradient
// direction, in acquisition order — and leaves the rest (an isotropic image:
// b > 0, no direction) as 3-D files. dwi is nil unless at least one set has a
// direction and the 4-D file would hold two volumes or more.
func diffusionSplit(sets *seriesSets, files []*niftiFile) (dwi, rest []int) {
	directional := 0
	for g, idx := range sets.sets {
		e := files[idx[0]].setTags
		switch {
		case e.gradient != "":
			directional++
			dwi = append(dwi, g)
		case e.bValue != nil && *e.bValue == 0:
			dwi = append(dwi, g)
		default:
			rest = append(rest, g)
		}
	}
	if directional == 0 || len(dwi) < 2 {
		all := make([]int, len(sets.sets))
		for g := range all {
			all[g] = g
		}
		return nil, all
	}
	return dwi, rest
}

// fslBvec is a gradient direction (LPS, as DICOM states it) in FSL's
// convention: components along the file's voxel axes, the first negated when
// the affine's determinant is positive. axes are the source volume's column,
// row and slice directions (LPS). Zero for no direction.
func fslBvec(g vec3, axes [3]vec3, l volumeLayout, aff affine) [3]float64 {
	u, ok := g.unit()
	if !ok {
		return [3]float64{}
	}
	var b [3]float64
	for j := 0; j < 3; j++ {
		d := axes[l.src[j]]
		if l.flip[j] {
			d = d.scale(-1)
		}
		b[j] = u.dot(d)
	}
	m := [3][3]float64{
		{aff[0][0], aff[0][1], aff[0][2]},
		{aff[1][0], aff[1][1], aff[1][2]},
		{aff[2][0], aff[2][1], aff[2][2]},
	}
	if det33(m) > 0 {
		b[0] = -b[0]
	}
	return b
}

// setDiffusionVectors fills v's b-values and vectors from its groups, one per
// volume; a b = 0 volume's vector is zero whatever its header says.
func setDiffusionVectors(v *niftiVolume, groups [][]*niftiFile, nHat vec3) {
	f0 := groups[0][0]
	axes := [3]vec3{f0.r, f0.c, nHat}
	for _, g := range groups {
		e := g[0].setTags
		b := 0.0
		if e.bValue != nil {
			b = *e.bValue
		}
		vec := [3]float64{}
		if b != 0 {
			vec = fslBvec(g[0].grad, axes, v.layout, v.aff)
		}
		v.bvals = append(v.bvals, b)
		v.bvecs = append(v.bvecs, vec)
	}
}

// ── Timing ────────────────────────────────────────────────────────────────────

// leadFile is the image a group's timing is read from: the earliest
// acquired, then the lowest numbered.
func leadFile(files []*niftiFile) *niftiFile {
	lead := files[0]
	for _, f := range files[1:] {
		a, b := f.acqSec, lead.acqSec
		switch {
		case !math.IsNaN(a) && (math.IsNaN(b) || a < b):
			lead = f
		case (a == b || math.IsNaN(a) && math.IsNaN(b)) && f.instance < lead.instance:
			lead = f
		}
	}
	return lead
}

// frameTimingOf reads one frame's timing from its lead image. A start is kept
// to the microsecond, the precision Acquisition Time is written to.
func frameTimingOf(files []*niftiFile) niftiFrameTiming {
	lead := leadFile(files)
	t := niftiFrameTiming{
		start:   math.NaN(),
		dur:     lead.frameDurMs / 1000,
		ref:     lead.frameRefMs / 1000,
		decay:   lead.decayFactor,
		scatter: lead.scatterFraction,
	}
	if !math.IsNaN(lead.acqSec) && !math.IsNaN(lead.seriesSec) {
		t.start = math.Round(sinceSeriesStart(lead.acqSec, lead.seriesSec)*1e6) / 1e6
	}
	return t
}

// setVolumeTimes records, from the groups v was built of (one per volume),
// its first-acquired image and that image's acquisition time and, for PET,
// each frame's timing; for a dynamic series also pixdim[4]: the interval
// between frame starts when it never changes (to the millisecond), else 0, as
// dcm2niix writes it. The first-acquired image is where the sidecar reads the
// series' own values: in a multi-pass whole-body series such as Acquisition
// Number differ from bed to bed, and the first is the one the series began with.
func setVolumeTimes(v *niftiVolume, groups [][]*niftiFile) {
	var all []*niftiFile
	for _, g := range groups {
		all = append(all, g...)
	}
	lead := leadFile(all)
	v.leadPath, v.acqTime = lead.path, lead.acqTime
	if v.modality != "PT" {
		return
	}
	v.timing = make([]niftiFrameTiming, len(groups))
	for i, g := range groups {
		v.timing[i] = frameTimingOf(g)
	}
	if len(groups) < 2 {
		return
	}
	step := v.timing[1].start - v.timing[0].start
	for i := 1; i < len(v.timing); i++ {
		d := v.timing[i].start - v.timing[i-1].start
		if math.IsNaN(d) || math.Abs(d-step) > 0.001 {
			return
		}
	}
	if step > 0 {
		v.tStepSec = math.Round(step*1000) / 1000
	}
}
