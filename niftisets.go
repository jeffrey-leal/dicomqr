package main

// Two rules decide whether a stack of slices is one trustworthy volume, ported
// from dicomhdr-java, where they were set against its sample archives and the
// user's rulings (docs/review-2026-11-11.md there):
//
//   - seriesSetsExamine (SeriesSets.java): a series whose slice positions
//     repeat holds several co-located image sets — a diffusion series at two
//     b-values, a multi-echo acquisition, magnitude and phase — and stacking it
//     as one volume interleaves them. It is divided by whichever tag tells the
//     sets apart, or refused when none does. A single stray repeated slice
//     refuses the whole series: which of two different images belongs in the
//     volume is the reader's to say (user ruling).
//   - sliceSpacingOf (SliceSpacing.java): a NIfTI volume has one slice
//     spacing. Slices missing, or spacing so uneven that one spacing puts
//     volumes more than 1 % off, refuse; a small unevenness is converted with
//     a note.
//
// Each set becomes its own 3-D file (user decision 2026-12-10), so the port
// also gives every discriminator a file-name suffix.

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// positionQuantumMM is the grain slice positions are compared at. Image
// Position (Patient) is decimal text, so co-located slices agree exactly;
// rounding to a micrometre only guards against a vendor writing the same
// position two ways.
const positionQuantumMM = 1e-3

// quantizePosition is a slice position on that grain, for grouping.
func quantizePosition(mm float64) int64 { return int64(math.Round(mm / positionQuantumMM)) }

// setEntry is one slice's set-identifying tags and its position along the
// stack normal. Pointer fields are nil when the tag is absent, which is how a
// discriminator learns it does not apply.
type setEntry struct {
	position   int64
	sortable   float64
	instance   int
	bValue     *float64
	gradient   string // diffusionGradientText, "" for none
	seqName    string
	echo       *int
	echoTimeMs *float64
	temporal   *int
	acq        *int
	imageType  string // the values joined with '\', "" when absent
}

// seriesSets is a series divided into co-located image sets.
type seriesSets struct {
	sets     [][]int // indices into the entries, each set ordered by position
	labels   []string
	suffixes []string // file-name suffixes, each beginning "_"
	caption  string
	// diffusion: told apart by the standard b-value (with or without the
	// gradient direction), so niftidynamic.go may make them one 4-D file.
	diffusion bool
}

// seriesSetsExamine says which of three things the entries are: ordinary
// (both results zero), divisible into sets, or repeating in a way nothing here
// can divide (refusal, in words for the user).
func seriesSetsExamine(entries []setEntry) (*seriesSets, string) {
	refusal := setRefusalIfUnsplit(entries)
	if refusal == "" {
		return nil, ""
	}
	// Two sets of at least two slices is the smallest thing worth splitting.
	if len(entries) >= 4 {
		if s := seriesSetsSplit(entries); s != nil {
			return s, ""
		}
	}
	return nil, refusal
}

// setRefusalIfUnsplit is why repeating positions cannot be one volume, should
// seriesSetsSplit not divide them; "" when no position repeats. Every image at
// one position is a series in time (a contrast-bolus monitor) — refused rather
// than stacked into a volume of no thickness (user decision 2026-12-10).
func setRefusalIfUnsplit(entries []setEntry) string {
	multiplicity := map[int64]int{}
	for _, e := range entries {
		multiplicity[e.position]++
	}
	n, positions := len(entries), len(multiplicity)
	if positions == n {
		return ""
	}
	if positions == 1 {
		return fmt.Sprintf("its %d images are all at one slice position: a series in time, not a volume", n)
	}
	repeated, equal, first := 0, true, -1
	for _, m := range multiplicity {
		if m > 1 {
			repeated++
		}
		if first < 0 {
			first = m
		}
		equal = equal && m == first
	}
	if equal {
		return fmt.Sprintf("it has %d images at %d slice positions, %d at each, and nothing in its headers tells the sets apart",
			n, positions, first)
	}
	holds := "holds"
	if repeated != 1 {
		holds = "hold"
	}
	return fmt.Sprintf("it has %d images at %d slice positions, %d of which %s more than one image",
		n, positions, repeated, holds)
}

// seriesSetsSplit divides entries whose positions all repeat the same number
// of times by the first discriminator that partitions them cleanly; nil when
// none does.
func seriesSetsSplit(entries []setEntry) *seriesSets {
	multiplicity := map[int64]int{}
	for _, e := range entries {
		multiplicity[e.position]++
	}
	positions := len(multiplicity)
	setCount := len(entries) / max(1, positions)
	if setCount < 2 || positions < 2 || positions*setCount != len(entries) {
		return nil
	}
	for _, m := range multiplicity {
		if m != setCount {
			return nil // ragged
		}
	}
	for _, d := range setDiscriminators {
		if s := trySetSplit(entries, d, positions, setCount); s != nil {
			return s
		}
	}
	return nil
}

// trySetSplit groups entries by one discriminator and validates the result:
// exactly setCount groups, each covering every position once. Groups are
// ordered by their lowest instance number — acquisition order, defined for
// every discriminator, unlike the key itself.
func trySetSplit(entries []setEntry, d setDiscriminator, positions, setCount int) *seriesSets {
	var order []string
	byKey := map[string][]int{}
	for i, e := range entries {
		k, ok := d.key(e, positions)
		if !ok {
			return nil // this discriminator does not apply to the whole series
		}
		if _, seen := byKey[k]; !seen {
			order = append(order, k)
		}
		byKey[k] = append(byKey[k], i)
	}
	if len(byKey) != setCount {
		return nil
	}
	groups := make([][]int, 0, len(order))
	for _, k := range order {
		g := byKey[k]
		covered := map[int64]bool{}
		for _, i := range g {
			covered[entries[i].position] = true
		}
		if len(g) != positions || len(covered) != positions {
			return nil
		}
		sort.SliceStable(g, func(a, b int) bool { return entries[g[a]].sortable < entries[g[b]].sortable })
		groups = append(groups, g)
	}
	minInstance := func(g []int) int {
		m := math.MaxInt
		for _, i := range g {
			m = min(m, entries[i].instance)
		}
		return m
	}
	sort.SliceStable(groups, func(a, b int) bool { return minInstance(groups[a]) < minInstance(groups[b]) })

	out := &seriesSets{caption: d.caption, diffusion: d.diffusion}
	for ord, g := range groups {
		first := entries[g[0]]
		out.sets = append(out.sets, g)
		out.labels = append(out.labels, d.label(first, ord))
		out.suffixes = append(out.suffixes, d.suffix(first, ord))
	}
	return out
}

// setDiscriminator is one way to tell co-located sets apart.
type setDiscriminator struct {
	caption   string
	diffusion bool // the standard diffusion tags
	key       func(e setEntry, setSize int) (string, bool)
	label     func(e setEntry, ordinal int) string
	suffix    func(e setEntry, ordinal int) string
}

// siemensBValue finds the b-value in a Siemens diffusion sequence name
// (*ep_b800t). Parsed for the label only, never for grouping, and shown beside
// the raw name so a misread is self-evident.
var siemensBValue = regexp.MustCompile(`ep2?_b(\d+)`)

// setDiscriminators, most specific first; the first that partitions the series
// cleanly wins, because vendors disagree about which tag carries the
// distinction. Time point is this port's addition: dicomhdr-java reads a
// dynamic series elsewhere (DynamicSeries), and here a time point is just one
// more set, written to its own file.
var setDiscriminators = []setDiscriminator{
	{ // the standard diffusion b-value (0018,9087)
		caption:   "b-value",
		diffusion: true,
		key: func(e setEntry, _ int) (string, bool) {
			if e.bValue == nil {
				return "", false
			}
			return strconv.FormatFloat(*e.bValue, 'g', -1, 64), true
		},
		label:  func(e setEntry, _ int) string { return formatBValue(*e.bValue) },
		suffix: func(e setEntry, _ int) string { return "_b" + trimNumber(*e.bValue) },
	},
	{ // b-value and gradient direction (0018,9089), as Philips writes several directions
		caption:   "b-value",
		diffusion: true,
		key: func(e setEntry, _ int) (string, bool) {
			if e.bValue == nil {
				return "", false
			}
			return strconv.FormatFloat(*e.bValue, 'g', -1, 64) + "|" + e.gradient, true
		},
		label: func(e setEntry, _ int) string {
			if e.gradient == "" {
				return formatBValue(*e.bValue)
			}
			return formatBValue(*e.bValue) + " (" + e.gradient + ")"
		},
		suffix: func(e setEntry, ordinal int) string {
			if e.gradient == "" {
				return "_b" + trimNumber(*e.bValue)
			}
			return fmt.Sprintf("_b%s_dir%d", trimNumber(*e.bValue), ordinal+1)
		},
	},
	{ // Siemens and Philips diffusion tell b-values apart only by sequence name
		caption: "Sequence",
		key: func(e setEntry, _ int) (string, bool) {
			return e.seqName, e.seqName != ""
		},
		label: func(e setEntry, _ int) string {
			if m := siemensBValue.FindStringSubmatch(e.seqName); m != nil {
				b, _ := strconv.ParseFloat(m[1], 64)
				return formatBValue(b) + " (" + e.seqName + ")"
			}
			return e.seqName
		},
		suffix: func(e setEntry, _ int) string {
			if m := siemensBValue.FindStringSubmatch(e.seqName); m != nil {
				return "_b" + m[1]
			}
			return "_" + niftiNamePart(e.seqName)
		},
	},
	{ // multi-echo (0018,0086); dcm2niix names these _e1, _e2
		caption: "Echo",
		key: func(e setEntry, _ int) (string, bool) {
			if e.echo == nil {
				return "", false
			}
			return strconv.Itoa(*e.echo), true
		},
		label: func(e setEntry, _ int) string {
			if e.echoTimeMs == nil {
				return fmt.Sprintf("Echo %d", *e.echo)
			}
			return fmt.Sprintf("Echo %d (TE %s ms)", *e.echo, strconv.FormatFloat(*e.echoTimeMs, 'g', 4, 64))
		},
		suffix: func(e setEntry, _ int) string { return fmt.Sprintf("_e%d", *e.echo) },
	},
	{ // time points of a dynamic series (0020,0100)
		caption: "Time point",
		key: func(e setEntry, _ int) (string, bool) {
			if e.temporal == nil {
				return "", false
			}
			return strconv.Itoa(*e.temporal), true
		},
		label:  func(e setEntry, _ int) string { return fmt.Sprintf("Time point %d", *e.temporal) },
		suffix: func(e setEntry, _ int) string { return fmt.Sprintf("_t%d", *e.temporal) },
	},
	{ // repeated acquisitions (0020,0012)
		caption: "Acquisition",
		key: func(e setEntry, _ int) (string, bool) {
			if e.acq == nil {
				return "", false
			}
			return strconv.Itoa(*e.acq), true
		},
		label:  func(e setEntry, _ int) string { return fmt.Sprintf("Acquisition %d", *e.acq) },
		suffix: func(e setEntry, _ int) string { return fmt.Sprintf("_a%d", *e.acq) },
	},
	{ // kinds of image of one acquisition, told apart only by Image Type
		caption: "Image type",
		key: func(e setEntry, _ int) (string, bool) {
			return e.imageType, e.imageType != ""
		},
		label:  func(e setEntry, _ int) string { return imageTypeKind(e.imageType) },
		suffix: func(e setEntry, _ int) string { return "_" + niftiNamePart(imageTypeKind(e.imageType)) },
	},
	{ // nothing but their place in the numbering
		caption: "Set",
		key: func(e setEntry, setSize int) (string, bool) {
			if e.instance <= 0 {
				return "", false
			}
			return strconv.Itoa((e.instance - 1) / setSize), true
		},
		label:  func(_ setEntry, ordinal int) string { return fmt.Sprintf("Set %d", ordinal+1) },
		suffix: func(_ setEntry, ordinal int) string { return fmt.Sprintf("_set%d", ordinal+1) },
	},
}

// imageTypeKind is Image Type's third value — the kind of image (M, P, W, F,
// SW_M_FFE) — or the whole text when it has none.
func imageTypeKind(imageType string) string {
	values := strings.Split(imageType, `\`)
	if len(values) > 2 && strings.TrimSpace(values[2]) != "" {
		return strings.TrimSpace(values[2])
	}
	return imageType
}

func formatBValue(b float64) string { return "b = " + trimNumber(b) }

// trimNumber is a number without a needless decimal part: 800, 2.5.
func trimNumber(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// diffusionGradientText is a diffusion direction as text to two decimals: the
// same for every slice of one set whatever the last digits of its cosines, and
// what the set's label shows. "" when absent, not three numbers, or all zero
// (what Philips gives b = 0 and the trace image: no direction).
func diffusionGradientText(g []float64) string {
	if len(g) != 3 || (math.Abs(g[0]) < 0.005 && math.Abs(g[1]) < 0.005 && math.Abs(g[2]) < 0.005) {
		return ""
	}
	parts := make([]string, 3)
	for i, v := range g {
		r := math.RoundToEven(v*100) / 100
		if r == 0 {
			r = 0 // no minus sign on a rounded zero, or one set would become two
		}
		parts[i] = strconv.FormatFloat(r, 'f', 2, 64)
	}
	return strings.Join(parts, ", ")
}

// ── Slice spacing ─────────────────────────────────────────────────────────────

// sliceSpacingTolerance: an interval this far from the median, as a fraction
// of it, is uneven, and volumes this far off are refused. One figure for both
// (dicomhdr-java user decision D2).
const sliceSpacingTolerance = 0.01

// sliceSpacingWholeMultiple is how near a whole multiple of the median an
// interval must be to count as slices missing.
const sliceSpacingWholeMultiple = 0.05

// sliceSpacing is the verdict on a stack's slice positions. refusal and note
// are mutually exclusive; both empty means evenly spaced.
type sliceSpacing struct {
	refusal  string
	note     string
	medianMM float64
	meanMM   float64
}

// sliceSpacingOf judges slice positions along the stack normal, in any order.
// Fewer than three positions, or positions repeating until the median
// interval is zero, have no spacing to judge.
func sliceSpacingOf(positions []float64) sliceSpacing {
	if len(positions) < 3 {
		return sliceSpacing{}
	}
	z := append([]float64(nil), positions...)
	sort.Float64s(z)
	n := len(z) - 1
	d := make([]float64, n)
	for i := 0; i < n; i++ {
		d[i] = z[i+1] - z[i]
	}
	sorted := append([]float64(nil), d...)
	sort.Float64s(sorted)
	median := sorted[n/2]
	mean := (z[n] - z[0]) / float64(n)
	if !(median > 0) {
		return sliceSpacing{}
	}
	uneven, missing, gaps := 0, 0, 0
	smallest, largest := math.Inf(1), math.Inf(-1)
	for _, v := range d {
		if math.Abs(v-median)/median <= sliceSpacingTolerance {
			continue
		}
		uneven++
		smallest, largest = min(smallest, v), max(largest, v)
		multiple := v / median
		whole := math.Round(multiple)
		if whole >= 2 && math.Abs(multiple-whole) <= sliceSpacingWholeMultiple {
			missing += int(whole) - 1
			gaps++
		}
	}
	out := sliceSpacing{medianMM: median, meanMM: mean}
	if uneven == 0 {
		return out
	}
	volumeError := mean/median - 1
	if gaps > 0 {
		what := fmt.Sprintf("%d slices", missing)
		if missing == 1 {
			what = "a slice"
		}
		where := fmt.Sprintf("%d places", gaps)
		if gaps == 1 {
			where = "one place"
		}
		out.refusal = fmt.Sprintf("it has %s missing (in %s, where the spacing is otherwise %s mm)",
			what, where, spacingMM(median))
		return out
	}
	if math.Abs(volumeError) > sliceSpacingTolerance {
		// The whole spread, the usual spacing included.
		out.refusal = fmt.Sprintf("its slice spacing is uneven (%s to %s mm), which would put volumes off by about %s %%",
			spacingMM(sorted[0]), spacingMM(sorted[n-1]), spacingPercent(volumeError))
		return out
	}
	spread := spacingMM(largest)
	if spacingMM(smallest) != spacingMM(largest) {
		spread = spacingMM(smallest) + " to " + spacingMM(largest)
	}
	verb := "are"
	if uneven == 1 {
		verb = "is"
	}
	out.note = fmt.Sprintf("Uneven slice spacing: %d of %d intervals %s not %s mm (%s mm). The file has one spacing, the mean, so volumes in it are off by about %s %%.",
		uneven, n, verb, spacingMM(median), spread, spacingPercent(volumeError))
	return out
}

func spacingMM(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// spacingPercent is a magnitude to one decimal under 10 %, whole above: never
// "0.0" for a real error, the smallest said being 0.1.
func spacingPercent(fraction float64) string {
	p := math.Abs(fraction) * 100
	if p < 9.95 {
		return strconv.FormatFloat(max(p, 0.1), 'f', 1, 64)
	}
	return strconv.FormatFloat(p, 'f', 0, 64)
}
