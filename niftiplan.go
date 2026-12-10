package main

// Planning a DICOM → NIfTI conversion: which files make which volumes, and why
// the rest do not.
//
// Everything here works from headers alone (readDicomHeader), so the plan the
// user confirms is complete before a single pixel is decoded, and the run that
// follows only has to carry it out. A series is cut into stacks — slices
// sharing an orientation, a matrix, a pixel spacing and a pixel format — and
// each stack is judged by the two rules in niftisets.go: co-located sets are
// divided into one file each, and a stack whose spacing cannot be represented
// by one slice spacing is refused. What is not a volume at all is skipped with
// a reason: a single image (a topogram, one radial of a MIP — user decision
// 2026-12-10), a series in time at one position (refused, same decision), a
// cine loop, a report, a colour capture.
//
// A reconstructed NM SPECT arrives as one multi-frame file whose frames are
// the slices. Its geometry is stated once, in the Detector Information
// Sequence, and each frame's position is synthesised from the Slice Vector
// and Spacing Between Slices — signed, which is the point: the sample µ-map
// states a negative spacing, which dcm2niix ignores (placing that volume
// 160 mm too high, its slices reversed). Ported from dicomhdr-java's
// SlicedMultiFrame.

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	sdicom "github.com/suyashkumar/dicom"
	"github.com/suyashkumar/dicom/pkg/tag"
)

// Explicit VR Big Endian: retired, but the library reads it natively.
const tsExplicitVRBE = "1.2.840.10008.1.2.2"

// niftiOrientationTolerance is how far apart two slices' row or column
// directions may be and still belong to one stack — and how far a stack may
// lean off its normal before it is gantry tilt. 0.1°: the sample reformats
// show up to 0.03° of apparent tilt from decimal rounding alone, and the
// smallest real gantry tilt is whole degrees.
var niftiOrientationTolerance = math.Cos(0.1 * math.Pi / 180)

// niftiFile is what the planner reads from one file's header.
type niftiFile struct {
	path    string
	readErr error

	sop, seriesUID, modality string
	seriesDesc, seriesNumber string
	instance, frames         int
	rows, cols, spp          int
	bitsAlloc, bitsStored    int
	highBit, pixelRep        int
	photometric, ts          string
	enhanced                 bool
	imageType                string
	geometry                 bool // orientation, position and spacing all usable
	r, c, ipp                vec3
	dRow, dCol               float64
	slope, inter             float64
	setTags                  setEntry
	mr3D, epi                bool
	trSec                    float64
	sliceVector              []int
	sliceStep                float64

	// Time and diffusion: what a dynamic PET series is divided into time
	// frames by (niftidynamic.go), the sidecar's timing, and a diffusion
	// volume's direction.
	acqTime             string  // Acquisition Time as written, "" when absent
	acqSec, seriesSec   float64 // seconds of day; NaN when absent
	imageIndex          int     // PET Image Index, 0 when absent
	timeSlices, nSlices int     // PET Number of Time Slices / of Slices, 0 when absent
	frameRefMs          float64 // Frame Reference Time; NaN when absent
	frameDurMs          float64 // Actual Frame Duration; NaN when absent
	decayFactor         float64 // NaN when absent
	scatterFraction     float64 // NaN when absent
	grad                vec3    // Diffusion Gradient Orientation (LPS); zero when absent
}

// encapsulated reports whether the pixel data is compressed.
func (f *niftiFile) encapsulated() bool {
	switch f.ts {
	case tsImplicitVRLE, tsExplicitVRLE, tsExplicitVRBE, "":
		return false
	}
	return true
}

// readNiftiFile reads one header.
func readNiftiFile(path string) niftiFile {
	f := niftiFile{path: path}
	ds, err := readDicomHeader(path)
	if err != nil {
		f.readErr = err
		return f
	}
	f.fromHeader(&ds)
	return f
}

// fromHeader fills f from a parsed header. Split from readNiftiFile so the
// rules can be driven from synthetic datasets.
func (f *niftiFile) fromHeader(ds *sdicom.Dataset) {
	f.sop = datasetString(ds, tag.SOPInstanceUID)
	f.seriesUID = datasetString(ds, tag.SeriesInstanceUID)
	f.modality = strings.ToUpper(datasetString(ds, tag.Modality))
	f.seriesDesc = datasetString(ds, tag.SeriesDescription)
	f.seriesNumber = datasetString(ds, tag.SeriesNumber)
	if f.seriesNumber == "" {
		if n, ok := datasetFloat(ds, tag.SeriesNumber); ok {
			f.seriesNumber = strconv.Itoa(int(n))
		}
	}
	f.instance = datasetInt(ds, tag.InstanceNumber, 0)
	f.frames = max(1, datasetInt(ds, tag.NumberOfFrames, 1))
	f.rows = datasetInt(ds, tag.Rows, 0)
	f.cols = datasetInt(ds, tag.Columns, 0)
	f.spp = datasetInt(ds, tag.SamplesPerPixel, 1)
	f.bitsAlloc = datasetInt(ds, tag.BitsAllocated, 0)
	f.bitsStored = datasetInt(ds, tag.BitsStored, f.bitsAlloc)
	f.highBit = datasetInt(ds, tag.HighBit, f.bitsStored-1)
	f.pixelRep = datasetInt(ds, tag.PixelRepresentation, 0)
	f.photometric = strings.ToUpper(datasetString(ds, tag.PhotometricInterpretation))
	f.ts = datasetTransferSyntaxUID(ds)
	_, perFrameErr := ds.FindElementByTag(tag.PerFrameFunctionalGroupsSequence)
	f.enhanced = perFrameErr == nil
	f.imageType = strings.Join(trimmedStrings(datasetStrings(ds, tag.ImageType)), `\`)

	f.slope, f.inter = 1, 0
	if v, ok := datasetFloat(ds, tag.RescaleSlope); ok && v != 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
		f.slope = v
	}
	if v, ok := datasetFloat(ds, tag.RescaleIntercept); ok && !math.IsNaN(v) && !math.IsInf(v, 0) {
		f.inter = v
	}
	if isPhilips(datasetString(ds, tag.Manufacturer)) {
		f.slope, f.inter = philipsRealWorldScaling(ds, f.slope, f.inter)
	}

	// Geometry. A multi-frame NM image states orientation and first position
	// once, in the Detector Information Sequence, with nothing at the top level.
	iopSrc, ippSrc := ds, ds
	if f.modality == "NM" && f.frames > 1 {
		if det := sequenceItems(ds, tag.DetectorInformationSequence); len(det) > 0 {
			if len(datasetFloats(det[0], tag.ImageOrientationPatient)) >= 6 {
				iopSrc = det[0]
			}
			if len(datasetFloats(det[0], tag.ImagePositionPatient)) >= 3 {
				ippSrc = det[0]
			}
		}
	}
	iop := datasetFloats(iopSrc, tag.ImageOrientationPatient)
	ipp := datasetFloats(ippSrc, tag.ImagePositionPatient)
	ps := datasetFloats(ds, tag.PixelSpacing)
	if len(iop) >= 6 && len(ipp) >= 3 && len(ps) >= 2 && ps[0] > 0 && ps[1] > 0 {
		r, okR := vec3{iop[0], iop[1], iop[2]}.unit()
		c, okC := vec3{iop[3], iop[4], iop[5]}.unit()
		if okR && okC && math.Abs(r.dot(c)) < 0.01 {
			f.geometry = true
			f.r, f.c = r, c
			f.ipp = vec3{ipp[0], ipp[1], ipp[2]}
			f.dRow, f.dCol = ps[0], ps[1]
		}
	}

	// What tells co-located sets apart (niftisets.go).
	e := &f.setTags
	e.instance = f.instance
	if v, ok := datasetFloat(ds, tag.DiffusionBValue); ok {
		e.bValue = &v
	}
	e.gradient = diffusionGradientText(datasetFloats(ds, tag.DiffusionGradientOrientation))
	e.seqName = datasetString(ds, tag.SequenceName)
	if v, ok := datasetFloat(ds, tag.EchoNumbers); ok {
		n := int(v)
		e.echo = &n
	}
	if v, ok := datasetFloat(ds, tag.EchoTime); ok {
		e.echoTimeMs = &v
	}
	if v, ok := datasetFloat(ds, tag.TemporalPositionIdentifier); ok {
		n := int(v)
		e.temporal = &n
	}
	if v, ok := datasetFloat(ds, tag.AcquisitionNumber); ok {
		n := int(v)
		e.acq = &n
	}
	e.imageType = f.imageType

	// dcm2niix's MR 3D rule (is3DAcq && !isEPI), which picks its layout.
	if f.modality == "MR" {
		f.mr3D = strings.HasPrefix(strings.ToUpper(datasetString(ds, tag.MRAcquisitionType)), "3D")
		f.epi = strings.HasPrefix(strings.ToUpper(datasetString(ds, tag.EchoPlanarPulseSequence)), "Y") ||
			strings.Contains(strings.ToUpper(strings.Join(datasetStrings(ds, tag.ScanningSequence), `\`)), "EP")
		if tr, ok := datasetFloat(ds, tag.RepetitionTime); ok && tr > 0 {
			f.trSec = tr / 1000
		}
	}

	f.acqTime = datasetString(ds, tag.AcquisitionTime)
	f.acqSec = dicomTimeSeconds(f.acqTime)
	f.seriesSec = dicomTimeSeconds(datasetString(ds, tag.SeriesTime))
	f.imageIndex = datasetInt(ds, tag.ImageIndex, 0)
	f.timeSlices = datasetInt(ds, tag.NumberOfTimeSlices, 0)
	f.nSlices = datasetInt(ds, tag.NumberOfSlices, 0)
	f.frameRefMs = datasetFloatOrNaN(ds, tag.FrameReferenceTime)
	f.frameDurMs = datasetFloatOrNaN(ds, tag.ActualFrameDuration)
	f.decayFactor = datasetFloatOrNaN(ds, tag.DecayFactor)
	f.scatterFraction = datasetFloatOrNaN(ds, tag.ScatterFractionFactor)
	if g := datasetFloats(ds, tag.DiffusionGradientOrientation); len(g) == 3 {
		f.grad = vec3{g[0], g[1], g[2]}
	}

	if f.modality == "NM" && f.frames > 1 {
		if sv := datasetIntsLoose(ds, tag.SliceVector); len(sv) == f.frames {
			f.sliceVector = sv
		}
		f.sliceStep = 1
		if v, ok := datasetFloat(ds, tag.SpacingBetweenSlices); ok && v != 0 {
			f.sliceStep = v
		} else if v, ok := datasetFloat(ds, tag.SliceThickness); ok && v > 0 {
			f.sliceStep = v
		}
	}
}

// isPhilips reports whether a Manufacturer value names Philips. dcm2niix tests
// only the first two letters ("PH"); every Philips value seen spells the name
// out, and the full word cannot catch another maker.
func isPhilips(manufacturer string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(manufacturer)), "PHILIPS")
}

// philipsRealWorldMapping is the first item of a Philips image's Real World
// Value Mapping Sequence (0040,9096): the slope and intercept, ok false when
// there is no usable slope.
func philipsRealWorldMapping(ds *sdicom.Dataset) (slope, inter float64, ok bool) {
	items := sequenceItems(ds, tag.RealWorldValueMappingSequence)
	if len(items) == 0 {
		return 0, 0, false
	}
	slope, ok = datasetFloat(items[0], tag.RealWorldValueSlope)
	// dcm2niix discards a slope above 1e38 (an unset FD); a zero slope maps
	// every value to one and cannot be a scaling.
	if !ok || slope == 0 || math.IsNaN(slope) || math.Abs(slope) > 1e38 {
		return 0, 0, false
	}
	if v, vok := datasetFloat(items[0], tag.RealWorldValueIntercept); vok && !math.IsNaN(v) && !math.IsInf(v, 0) {
		inter = v
	}
	return slope, inter, true
}

// philipsRealWorldScaling applies dcm2niix's rule for Philips images (user
// decision 2026-12-10: match it): the Real World Value slope replaces the
// rescale slope only when that is 1 or absent, and the Real World Value
// intercept replaces the rescale intercept only when that is 0 or absent —
// "precedence to the standard value", nii_dicom.cpp. Philips MR as archived
// here carries no Rescale Slope at all, so its Real World Value slope
// (0.985836 on the sample diffusion series) is its only scaling, while
// Philips CT key images carry Rescale Intercept −8192 beside a Real World
// Value intercept of +24576, which must not win. Philips' private precise
// scale (2005,100E), which dcm2niix also applies by default, is not read:
// none of the 1,334 surveyed series carries it.
func philipsRealWorldScaling(ds *sdicom.Dataset, slope, inter float64) (float64, float64) {
	rwSlope, rwInter, ok := philipsRealWorldMapping(ds)
	if !ok {
		return slope, inter
	}
	if slope == 1 {
		slope = rwSlope
	}
	if inter == 0 {
		inter = rwInter
	}
	return slope, inter
}

// datasetFloatOrNaN is datasetFloat with absence as NaN, for values whose
// absence must stay distinguishable from zero.
func datasetFloatOrNaN(ds *sdicom.Dataset, t tag.Tag) float64 {
	if v, ok := datasetFloat(ds, t); ok && !math.IsInf(v, 0) {
		return v
	}
	return math.NaN()
}

// dicomTimeSeconds reads a TM value (HHMMSS.FFFFFF, with or without the
// retired colons, minutes and seconds optional) as seconds of the day; NaN
// when it is not one.
func dicomTimeSeconds(tm string) float64 {
	t := strings.ReplaceAll(strings.TrimSpace(tm), ":", "")
	if len(t) < 2 {
		return math.NaN()
	}
	whole, frac, _ := strings.Cut(t, ".")
	if len(whole) != 2 && len(whole) != 4 && len(whole) != 6 {
		return math.NaN()
	}
	secs := 0.0
	for i, unit := range []float64{3600, 60, 1} {
		if 2*i >= len(whole) {
			break
		}
		n, err := strconv.Atoi(whole[2*i : 2*i+2])
		if err != nil || n < 0 {
			return math.NaN()
		}
		secs += float64(n) * unit
	}
	if frac != "" {
		f, err := strconv.ParseFloat("0."+frac, 64)
		if err != nil {
			return math.NaN()
		}
		secs += f
	}
	return secs
}

// datasetIntsLoose reads a multi-valued integer attribute stored as binary
// integers or as text.
func datasetIntsLoose(ds *sdicom.Dataset, t tag.Tag) []int {
	vals := datasetFloats(ds, t)
	out := make([]int, len(vals))
	for i, v := range vals {
		out[i] = int(v)
	}
	return out
}

func trimmedStrings(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.TrimSpace(s)
	}
	return out
}

// readNiftiFiles reads every header, scanWorkers at a time, in the order
// given. progress follows startPacedProgress's contract. A cancelled read
// returns nil.
func readNiftiFiles(ctx context.Context, paths []string, progress func(done, total int)) []niftiFile {
	out := make([]niftiFile, len(paths))
	total := len(paths)
	var done atomic.Int64
	var publish func()
	if progress != nil {
		publish = func() { progress(int(done.Load()), total) }
	}
	stop := startPacedProgress(scanProgressInterval, publish)
	var next atomic.Int64
	var wg sync.WaitGroup
	for range scanWorkers(total) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= total {
					return
				}
				out[i] = readNiftiFile(paths[i])
				done.Add(1)
			}
		}()
	}
	wg.Wait()
	stop()
	if ctx.Err() != nil {
		return nil
	}
	if progress != nil {
		progress(total, total)
	}
	return out
}

// ── The plan ──────────────────────────────────────────────────────────────────

// niftiDatatype is a NIfTI-1 voxel type.
type niftiDatatype struct {
	code   int16
	bitpix int16
	name   string
}

var (
	niftiUint8   = niftiDatatype{2, 8, "uint8"}
	niftiInt16   = niftiDatatype{4, 16, "int16"}
	niftiFloat32 = niftiDatatype{16, 32, "float32"}
	niftiInt8    = niftiDatatype{256, 8, "int8"}
	niftiUint16  = niftiDatatype{512, 16, "uint16"}
)

func (d niftiDatatype) bytes() int { return int(d.bitpix) / 8 }

// niftiSliceRef is one 2-D image of a volume: a file, or one frame of one.
type niftiSliceRef struct {
	path         string
	frame        int // 0-based
	frames       int // frames in the file
	pos          vec3
	proj         float64 // pos · n̂
	slope, inter float64
	bits         storedBits
	ts           string
	encapsulated bool
	bitsAlloc    int
	instance     int
}

// niftiVolume is one output file.
type niftiVolume struct {
	name     string // file name without extension
	series   string // the source series, for display
	label    string // the set or stack within the series, "" for a whole series
	modality string
	slices   []niftiSliceRef // ascending along n̂
	rows     int
	cols     int
	srcDims  [3]int // columns, rows, slices
	layout   volumeLayout
	dims     [3]int
	pixdim   [3]float64
	aff      affine
	dtype    niftiDatatype
	sclSlope float64
	sclInter float64
	toFloat  bool // rescale varies by slice: values written rescaled, as float32
	trSec    float64
	notes    []string

	// A 4-D volume (niftidynamic.go): slices holds each 3-D volume's slices
	// in turn, nt of them.
	nt       int     // volumes along the fourth dimension; 1 for a 3-D file
	fourth   string  // what they are, for display: "time frames", "diffusion volumes"
	tStepSec float64 // pixdim[4] outside MR: the interval between time frames, 0 when uneven

	timing   []niftiFrameTiming // PET: one per time frame (one for a 3-D volume)
	bvals    []float64          // diffusion 4-D: one per volume
	bvecs    [][3]float64       // diffusion 4-D: one per volume, in FSL's convention
	acqTime  string             // the earliest Acquisition Time of its images, as written
	leadPath string             // its first-acquired image, whose header the sidecar reads
}

// sliceCount is the number of slices in each 3-D volume.
func (v *niftiVolume) sliceCount() int { return v.srcDims[2] }

// volumes is the length of the fourth dimension.
func (v *niftiVolume) volumes() int { return max(1, v.nt) }

// voxelBytes is the volume's uncompressed data size.
func (v *niftiVolume) voxelBytes() int64 {
	return int64(v.dims[0]) * int64(v.dims[1]) * int64(v.dims[2]) * int64(v.volumes()) * int64(v.dtype.bytes())
}

// niftiSkip is a group of images not converted, and why.
type niftiSkip struct {
	series  string
	images  int
	reason  string
	refused bool // could have been a volume, but not a trustworthy one
}

// niftiPlan is the whole conversion, as the user confirms it.
type niftiPlan struct {
	volumes    []*niftiVolume
	skipped    []niftiSkip
	unreadable int
}

func (p niftiPlan) totalSlices() int {
	n := 0
	for _, v := range p.volumes {
		n += len(v.slices)
	}
	return n
}

// planNifti turns headers into a plan.
func planNifti(files []niftiFile) niftiPlan {
	var plan niftiPlan
	bySeries := map[string][]*niftiFile{}
	var seriesOrder []string
	for i := range files {
		f := &files[i]
		if f.readErr != nil {
			plan.unreadable++
			continue
		}
		key := f.seriesUID
		if _, seen := bySeries[key]; !seen {
			seriesOrder = append(seriesOrder, key)
		}
		bySeries[key] = append(bySeries[key], f)
	}
	sort.SliceStable(seriesOrder, func(a, b int) bool {
		fa, fb := bySeries[seriesOrder[a]][0], bySeries[seriesOrder[b]][0]
		na, errA := strconv.Atoi(fa.seriesNumber)
		nb, errB := strconv.Atoi(fb.seriesNumber)
		if errA == nil && errB == nil && na != nb {
			return na < nb
		}
		if (errA == nil) != (errB == nil) {
			return errA == nil
		}
		return seriesOrder[a] < seriesOrder[b]
	})
	for _, key := range seriesOrder {
		vols, skips := planNiftiSeries(bySeries[key])
		plan.volumes = append(plan.volumes, vols...)
		plan.skipped = append(plan.skipped, skips...)
	}
	uniqueNiftiNames(plan.volumes)
	return plan
}

// niftiStack is the slices of one series that share a geometry.
type niftiStack struct {
	files []*niftiFile
	nHat  vec3
}

// planNiftiSeries plans one series.
func planNiftiSeries(files []*niftiFile) ([]*niftiVolume, []niftiSkip) {
	sort.SliceStable(files, func(a, b int) bool {
		if files[a].instance != files[b].instance {
			return files[a].instance < files[b].instance
		}
		return files[a].path < files[b].path
	})
	first := files[0]
	display := seriesFolderName(first.seriesDesc, first.seriesNumber)
	base := niftiBaseName(first.seriesNumber, first.seriesDesc)

	var skips []niftiSkip
	skipCounts := map[string]int{}
	var skipOrder []string
	skip := func(reason string, n int) {
		if _, seen := skipCounts[reason]; !seen {
			skipOrder = append(skipOrder, reason)
		}
		skipCounts[reason] += n
	}

	// One instance found in two files is the same image twice, not a
	// repeated slice: keep the first.
	seenSOP := map[string]bool{}
	var stacks []*niftiStack
	var nmRecons []*niftiFile
	for _, f := range files {
		if f.sop != "" {
			if seenSOP[f.sop] {
				continue
			}
			seenSOP[f.sop] = true
		}
		if reason := niftiFileSkipReason(f); reason != "" {
			skip(reason, 1)
			continue
		}
		if f.frames > 1 {
			nmRecons = append(nmRecons, f)
			continue
		}
		placed := false
		for _, s := range stacks {
			if sameNiftiStack(s.files[0], f) {
				s.files = append(s.files, f)
				placed = true
				break
			}
		}
		if !placed {
			stacks = append(stacks, &niftiStack{files: []*niftiFile{f}, nHat: f.r.cross(f.c)})
		}
	}

	var vols []*niftiVolume
	refuse := func(label string, n int, reason string) {
		s := display
		if label != "" {
			s += " — " + label
		}
		skips = append(skips, niftiSkip{series: s, images: n, reason: reason, refused: true})
	}

	// Several stacks of one series (a three-plane localiser) are named by
	// their orientation, so only then is the suffix added.
	multiStack := 0
	for _, s := range stacks {
		if len(s.files) > 1 {
			multiStack++
		}
	}
	for _, s := range stacks {
		if len(s.files) == 1 {
			skip("a single image, not a volume", 1)
			continue
		}
		stackLabel, stackSuffix := "", ""
		if multiStack > 1 {
			stackSuffix = orientationSuffix(s.nHat)
			stackLabel = strings.TrimPrefix(stackSuffix, "_")
		}
		nHat, _ := s.nHat.unit()
		// A dynamic PET series repeats every position by design: it is
		// divided by time frame before the set rules see it.
		if isDynamicPET(s.files) {
			frames, why := petTimeFrames(s.files, nHat)
			if why == "" {
				var v *niftiVolume
				if v, why = buildVolumeSeries(frames, nHat); why == "" {
					v.series, v.label, v.fourth = display, stackLabel, "time frames"
					v.name = base + stackSuffix
					setVolumeTimes(v, frames)
					vols = append(vols, v)
					continue
				}
			}
			refuse(stackLabel, len(s.files), why)
			continue
		}
		entries := make([]setEntry, len(s.files))
		for i, f := range s.files {
			proj := f.ipp.dot(nHat)
			entries[i] = f.setTags
			entries[i].position = quantizePosition(proj)
			entries[i].sortable = proj
		}
		sets, refusal := seriesSetsExamine(entries)
		if refusal != "" {
			refuse(stackLabel, len(s.files), refusal)
			continue
		}
		groups := [][]int{nil}
		labels, suffixes := []string{stackLabel}, []string{""}
		if sets != nil {
			groups, labels, suffixes = sets.sets, sets.labels, sets.suffixes
			if stackLabel != "" {
				for i := range labels {
					labels[i] = stackLabel + ", " + labels[i]
				}
			}
		} else {
			all := make([]int, len(s.files))
			for i := range all {
				all[i] = i
			}
			groups[0] = all
		}
		membersOf := func(idx []int) []*niftiFile {
			members := make([]*niftiFile, len(idx))
			for i, j := range idx {
				members[i] = s.files[j]
			}
			return members
		}
		keep := make([]int, len(groups))
		for g := range keep {
			keep[g] = g
		}
		// Diffusion sets with directions: one 4-D file with .bval/.bvec; an
		// isotropic image beside them stays a 3-D file of its own.
		if sets != nil && sets.diffusion {
			if dwi, rest := diffusionSplit(sets, s.files); dwi != nil {
				dg := make([][]*niftiFile, len(dwi))
				n := 0
				for i, g := range dwi {
					dg[i] = membersOf(groups[g])
					n += len(dg[i])
				}
				if v, why := buildVolumeSeries(dg, nHat); why != "" {
					refuse(stackLabel, n, why)
				} else {
					v.series, v.label, v.fourth = display, stackLabel, "diffusion volumes"
					v.name = base + stackSuffix
					setDiffusionVectors(v, dg, nHat)
					setVolumeTimes(v, dg)
					vols = append(vols, v)
				}
				keep = rest
				for _, g := range rest {
					labels[g] += ", isotropic"
					suffixes[g] += "_iso"
				}
			}
		}
		for _, g := range keep {
			members := membersOf(groups[g])
			v, why := buildStackVolume(members, nHat)
			if why != "" {
				refuse(labels[g], len(members), why)
				continue
			}
			v.series, v.label = display, labels[g]
			v.name = base + stackSuffix + suffixes[g]
			setVolumeTimes(v, [][]*niftiFile{members})
			vols = append(vols, v)
		}
	}

	for i, f := range nmRecons {
		v, why := buildNMVolume(f)
		if why != "" {
			refuse("", f.frames, why)
			continue
		}
		v.series = display
		v.name = base
		setVolumeTimes(v, [][]*niftiFile{{f}})
		if len(nmRecons) > 1 {
			v.name = fmt.Sprintf("%s_i%d", base, max(f.instance, i+1))
			v.label = fmt.Sprintf("instance %d", max(f.instance, i+1))
		}
		vols = append(vols, v)
	}

	for _, reason := range skipOrder {
		skips = append(skips, niftiSkip{series: display, images: skipCounts[reason], reason: reason})
	}
	return vols, skips
}

// niftiFileSkipReason says why a file cannot be part of a volume, or "".
func niftiFileSkipReason(f *niftiFile) string {
	switch {
	case f.rows <= 0 || f.cols <= 0:
		return "not an image (a report, document or presentation state)"
	case f.spp != 1 || (f.photometric != "MONOCHROME1" && f.photometric != "MONOCHROME2" && f.photometric != ""):
		return "colour images are not converted"
	case f.bitsAlloc != 8 && f.bitsAlloc != 16:
		return fmt.Sprintf("%d-bit pixels are not converted", f.bitsAlloc)
	case f.enhanced:
		return "enhanced multi-frame images are not converted"
	case f.encapsulated() && !canDecompressSyntax(f.ts):
		return "no built-in decoder for " + niftiSyntaxName(f.ts)
	case f.frames > 1:
		if f.modality != "NM" {
			return "multi-frame images (cine loops) are not volumes"
		}
		switch kind := strings.ToUpper(imageTypeKind(f.imageType)); kind {
		case "RECON TOMO":
			if !f.geometry {
				return "the reconstruction has no position in the patient"
			}
			return ""
		case "TOMO", "GATED TOMO":
			return "SPECT projections, not a reconstructed volume"
		case "RECON GATED TOMO":
			return "gated reconstructions are not converted"
		default:
			return "planar NM images are not volumes"
		}
	case !f.geometry:
		return "no position in the patient (Image Position/Orientation missing)"
	}
	return ""
}

func niftiSyntaxName(ts string) string {
	if n, known := unsupportedTransferSyntaxNames[ts]; known {
		return n
	}
	return ts
}

// sameNiftiStack reports whether two single-frame images can share a volume.
func sameNiftiStack(a, b *niftiFile) bool {
	return a.rows == b.rows && a.cols == b.cols &&
		a.bitsAlloc == b.bitsAlloc && a.pixelRep == b.pixelRep &&
		math.Abs(a.dRow-b.dRow) <= 1e-4 && math.Abs(a.dCol-b.dCol) <= 1e-4 &&
		a.r.dot(b.r) >= niftiOrientationTolerance && a.c.dot(b.c) >= niftiOrientationTolerance
}

// buildStackVolume makes one volume of single-frame files.
func buildStackVolume(files []*niftiFile, nHat vec3) (*niftiVolume, string) {
	f0 := files[0]
	slices := make([]niftiSliceRef, len(files))
	for i, f := range files {
		slices[i] = sliceRefFor(f, 0, f.ipp, nHat)
	}
	return buildNiftiVolume(f0, slices, nHat)
}

// buildNMVolume makes one volume of a reconstructed NM file's frames: frame
// k sits (SliceVector[k] − SliceVector[0]) steps of Spacing Between Slices
// along the raw row × column normal from the stated position. The normal is
// deliberately not canonicalised and the spacing keeps its sign: either
// direction stacks correctly once sorted by position, and canonicalising would
// put the stack on the wrong side of its reference position whenever the
// frames run against the canonical direction.
func buildNMVolume(f *niftiFile) (*niftiVolume, string) {
	nHat, ok := f.r.cross(f.c).unit()
	if !ok {
		return nil, "its orientation is degenerate"
	}
	step := nHat.scale(f.sliceStep)
	slices := make([]niftiSliceRef, f.frames)
	for k := range slices {
		steps := k
		if f.sliceVector != nil {
			steps = f.sliceVector[k] - f.sliceVector[0]
		}
		slices[k] = sliceRefFor(f, k, f.ipp.add(step.scale(float64(steps))), nHat)
	}
	return buildNiftiVolume(f, slices, nHat)
}

func sliceRefFor(f *niftiFile, frame int, pos, nHat vec3) niftiSliceRef {
	ref := niftiSliceRef{
		path: f.path, frame: frame, frames: f.frames, pos: pos, proj: pos.dot(nHat),
		slope: f.slope, inter: f.inter, ts: f.ts, encapsulated: f.encapsulated(),
		bitsAlloc: f.bitsAlloc, instance: f.instance,
	}
	if ref.encapsulated {
		ref.bits = storedBitsOfDecoded(f.bitsAlloc, f.bitsStored, f.highBit, f.pixelRep)
	} else {
		ref.bits = storedBitsOf(f.bitsAlloc, f.bitsStored, f.highBit, f.pixelRep)
	}
	return ref
}

// buildNiftiVolume judges and lays out one stack of slices and chooses its
// voxel type; a non-empty string is why it is refused.
func buildNiftiVolume(f0 *niftiFile, slices []niftiSliceRef, nHat vec3) (*niftiVolume, string) {
	v, why := layoutNiftiVolume(f0, slices, nHat)
	if why != "" {
		return nil, why
	}
	setNiftiDatatype(v, f0)
	return v, ""
}

// setNiftiDatatype chooses the voxel type and scaling over every image of v.
func setNiftiDatatype(v *niftiVolume, f0 *niftiFile) {
	v.dtype, v.sclSlope, v.sclInter, v.toFloat = niftiDatatypeFor(f0, v.slices)
	if v.toFloat {
		v.notes = append(v.notes, "Rescale slope or intercept varies between images, so values are written rescaled, as float32.")
	}
}

// layoutNiftiVolume judges and lays out one stack of slices, leaving the
// voxel type to the caller; a non-empty string is why it is refused.
func layoutNiftiVolume(f0 *niftiFile, slices []niftiSliceRef, nHat vec3) (*niftiVolume, string) {
	if len(slices) < 2 {
		return nil, "it is a single image, not a volume"
	}
	sort.SliceStable(slices, func(a, b int) bool { return slices[a].proj < slices[b].proj })
	projs := make([]float64, len(slices))
	for i, s := range slices {
		projs[i] = s.proj
	}
	spacing := sliceSpacingOf(projs)
	if spacing.refusal != "" {
		return nil, spacing.refusal
	}
	n := len(slices)
	dSlice := (projs[n-1] - projs[0]) / float64(n-1)
	if !(dSlice > 0) {
		return nil, "its slices are all at one position"
	}
	if deg, tilted := stackTilt(slices, nHat); tilted {
		return nil, fmt.Sprintf("its slices do not stack straight along their normal (about %.1f° of gantry tilt or shift), which one NIfTI volume cannot hold without resampling", deg)
	}

	v := &niftiVolume{
		modality: f0.modality,
		slices:   slices,
		rows:     f0.rows,
		cols:     f0.cols,
		srcDims:  [3]int{f0.cols, f0.rows, n},
		trSec:    f0.trSec,
	}
	if spacing.note != "" {
		v.notes = append(v.notes, spacing.note)
	}
	if f0.photometric == "MONOCHROME1" {
		v.notes = append(v.notes, "Stored as MONOCHROME1 (higher values display darker); values are written as stored, as dcm2niix does.")
	}

	raw := rawStackAffine(f0.r, f0.c, nHat, f0.dCol, f0.dRow, dSlice, slices[0].pos)
	v.layout = flipYLayout
	if f0.mr3D && !f0.epi {
		v.layout = rawLayout
		if dcm2niixEquidistant(projs) {
			v.layout = orthoLayout(raw, v.srcDims)
		}
	}
	v.dims, v.pixdim, v.aff = v.layout.apply(raw, v.srcDims, [3]float64{f0.dCol, f0.dRow, dSlice})
	v.nt = 1
	return v, ""
}

// dcm2niixEquidistant is dcm2niix's own test before it re-orients an MR 3D
// acquisition (issue 539): every gap within 10 % of the first.
func dcm2niixEquidistant(sorted []float64) bool {
	if len(sorted) < 2 {
		return true
	}
	dx := sorted[1] - sorted[0]
	thr := math.Abs(dx) * 0.1
	for i := 2; i < len(sorted); i++ {
		if math.Abs(dx-(sorted[i]-sorted[i-1])) > thr {
			return false
		}
	}
	return true
}

// stackTilt reports whether the slices drift sideways as they advance — gantry
// tilt, or a series assembled from shifted stacks — beyond decimal rounding,
// and by about how many degrees.
func stackTilt(slices []niftiSliceRef, nHat vec3) (float64, bool) {
	tanTol := math.Tan(0.1 * math.Pi / 180)
	p0 := slices[0].pos
	worst, tilted := 0.0, false
	for _, s := range slices[1:] {
		d := s.pos.sub(p0)
		along := d.dot(nHat)
		perp := d.sub(nHat.scale(along)).norm()
		if perp > 0.05+math.Abs(along)*tanTol {
			tilted = true
		}
		if math.Abs(along) > 0 {
			worst = max(worst, math.Atan2(perp, math.Abs(along))*180/math.Pi)
		}
	}
	return worst, tilted
}

// niftiDatatypeFor picks the voxel type and scaling. dcm2niix's choices,
// except that the stored-bits rule decides the value range: 8-bit is uint8
// (int8 when signed, where dcm2niix writes uint8 regardless); signed 16-bit is
// int16, and so is unsigned 16-bit whose values are narrower than 16 bits;
// a full 16-bit unsigned value stays uint16 (user decision 2026-12-10). One
// rescale for every slice goes in scl_slope/scl_inter; a rescale that varies
// by slice cannot, so the values are rescaled and written as float32.
func niftiDatatypeFor(f0 *niftiFile, slices []niftiSliceRef) (dt niftiDatatype, slope, inter float64, toFloat bool) {
	slope, inter = slices[0].slope, slices[0].inter
	for _, s := range slices[1:] {
		if s.slope != slope || s.inter != inter {
			return niftiFloat32, 1, 0, true
		}
	}
	switch {
	case f0.bitsAlloc == 8 && f0.pixelRep == 1:
		dt = niftiInt8
	case f0.bitsAlloc == 8:
		dt = niftiUint8
	case f0.pixelRep == 1:
		dt = niftiInt16
	default:
		dt = niftiInt16
		for _, s := range slices {
			if s.bits.width >= 16 {
				dt = niftiUint16
				break
			}
		}
	}
	return dt, slope, inter, false
}

// ── Names ─────────────────────────────────────────────────────────────────────

// niftiBaseName is a series' file name: dcm2niix's default pattern (series
// number, then description) with everything but ASCII letters, digits, '.',
// '-' and '_' turned into '_', since NIfTI files are mostly read by scripts —
// a "µ-map" description gives "_-map", as it does in dcm2niix.
func niftiBaseName(number, desc string) string {
	var parts []string
	for _, s := range []string{number, desc} {
		if p := niftiNamePart(s); p != "" {
			parts = append(parts, p)
		}
	}
	name := strings.Join(parts, "_")
	if name == "" {
		name = "series"
	}
	name = truncateRunes(name, 64)
	if windowsReserved[strings.ToUpper(name)] {
		name = "_" + name
	}
	return safePathComponent(name)
}

// niftiNamePart reduces a tag value to file-name-safe text.
func niftiNamePart(s string) string {
	var b strings.Builder
	underscore := false
	for _, r := range strings.TrimSpace(s) {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			b.WriteRune(r)
			underscore = false
			continue
		}
		if !underscore {
			b.WriteRune('_')
			underscore = true
		}
	}
	return strings.Trim(b.String(), "_.")
}

// orientationSuffix names a stack by the patient axis its normal is closest
// to, or "obl" when it is not near any.
func orientationSuffix(n vec3) string {
	u, ok := n.unit()
	if !ok {
		return "_obl"
	}
	axis := 0
	for i := 1; i < 3; i++ {
		if math.Abs(u[i]) > math.Abs(u[axis]) {
			axis = i
		}
	}
	if math.Abs(u[axis]) < 0.8 {
		return "_obl"
	}
	return [3]string{"_sag", "_cor", "_ax"}[axis]
}

// uniqueNiftiNames numbers repeated names _2, _3, … in plan order. Compared
// case-insensitively, as Windows compares file names.
func uniqueNiftiNames(vols []*niftiVolume) {
	used := map[string]bool{}
	for _, v := range vols {
		name := v.name
		for n := 2; used[strings.ToLower(name)]; n++ {
			name = fmt.Sprintf("%s_%d", v.name, n)
		}
		used[strings.ToLower(name)] = true
		v.name = name
	}
}
