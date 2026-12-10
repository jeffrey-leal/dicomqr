package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdicom "github.com/suyashkumar/dicom"
	"github.com/suyashkumar/dicom/pkg/tag"
)

// tmText writes seconds of the day as a DICOM TM.
func tmText(sec float64) string {
	h := int(sec / 3600)
	m := int(sec/60) % 60
	s := sec - float64(h*3600+m*60)
	return fmt.Sprintf("%02d%02d%09.6f", h, m, s)
}

// dynamicPETFiles is a dynamic PET series of nt frames of nz slices,
// numbered by Image Index, laid out as a multi-pass whole-body: within a frame
// every slice has its own acquisition time and frame reference time, so only
// the index divides it.
func dynamicPETFiles(nt, nz int, mod func(f *niftiFile, t, z int)) []niftiFile {
	var files []niftiFile
	const seriesStart = 7*3600 + 17*60
	for t := 0; t < nt; t++ {
		for z := 0; z < nz; z++ {
			tt, zz := t, z
			inst := t*nz + z + 1
			files = append(files, headerFile("15", inst, float64(z)*3.3, func(f *niftiFile) {
				f.modality, f.seriesDesc = "PT", "PET Dyn"
				f.bitsStored, f.highBit = 16, 15
				f.timeSlices, f.nSlices = nt, nz
				f.imageIndex = inst
				f.seriesSec = seriesStart
				f.acqSec = seriesStart + float64(tt)*60 + float64(zz)
				f.acqTime = tmText(f.acqSec)
				f.frameDurMs = 45000
				f.frameRefMs = float64(tt)*60000 + 22500 + float64(zz)*1000
				f.decayFactor = 1 + 0.01*float64(tt)
				f.slope = 2
				if mod != nil {
					mod(f, tt, zz)
				}
			}))
		}
	}
	// Reversed: the planner orders by itself.
	for i, j := 0, len(files)-1; i < j; i, j = i+1, j-1 {
		files[i], files[j] = files[j], files[i]
	}
	return files
}

func TestDynamicPETIsOneFourDFile(t *testing.T) {
	plan := planNifti(dynamicPETFiles(3, 4, nil))
	if len(plan.volumes) != 1 || len(plan.skipped) != 0 {
		t.Fatalf("plan: %d volumes, skipped %+v", len(plan.volumes), plan.skipped)
	}
	v := plan.volumes[0]
	if v.name != "15_PET_Dyn" || v.volumes() != 3 || v.sliceCount() != 4 || len(v.slices) != 12 {
		t.Fatalf("%q: %d volumes of %d slices, %d refs", v.name, v.volumes(), v.sliceCount(), len(v.slices))
	}
	for i, s := range v.slices {
		if want := i + 1; s.instance != want {
			t.Errorf("slice %d is instance %d, want %d (frame by frame, each along the normal)", i, s.instance, want)
		}
	}
	if v.dtype != niftiUint16 || v.sclSlope != 2 || v.toFloat {
		t.Errorf("type %s slope %v float %v", v.dtype.name, v.sclSlope, v.toFloat)
	}
	if v.voxelBytes() != 4*4*4*3*2 {
		t.Errorf("voxel bytes %d", v.voxelBytes())
	}
	// Timing comes from each frame's first-acquired image.
	if len(v.timing) != 3 {
		t.Fatalf("timing %+v", v.timing)
	}
	for i, tm := range v.timing {
		if tm.start != float64(i)*60 || tm.dur != 45 || tm.ref != float64(i)*60+22.5 || math.Abs(tm.decay-(1+0.01*float64(i))) > 1e-12 {
			t.Errorf("frame %d timing %+v", i, tm)
		}
	}
	if v.tStepSec != 60 {
		t.Errorf("pixdim[4] %v, want the even 60 s between frame starts", v.tStepSec)
	}
	if v.acqTime != tmText(7*3600+17*60) || v.leadPath != "15-1" {
		t.Errorf("acquisition time %q from %q; want the first frame's first slice", v.acqTime, v.leadPath)
	}
}

func TestDynamicPETUnevenFramesHaveNoTimeStep(t *testing.T) {
	plan := planNifti(dynamicPETFiles(3, 2, func(f *niftiFile, t, _ int) {
		f.acqSec = f.seriesSec + []float64{0, 10, 30}[t]
		f.acqTime = tmText(f.acqSec)
	}))
	if len(plan.volumes) != 1 || plan.volumes[0].tStepSec != 0 {
		t.Fatalf("plan %+v skipped %+v", plan.volumes, plan.skipped)
	}
}

func TestDynamicPETRescaleDifferingByFrameIsFloat32(t *testing.T) {
	plan := planNifti(dynamicPETFiles(2, 3, func(f *niftiFile, t, _ int) { f.slope = float64(t + 1) }))
	if len(plan.volumes) != 1 {
		t.Fatalf("plan %+v skipped %+v", plan.volumes, plan.skipped)
	}
	v := plan.volumes[0]
	if !v.toFloat || v.dtype != niftiFloat32 || v.sclSlope != 1 || len(v.notes) != 1 {
		t.Errorf("type %s float %v slope %v notes %q", v.dtype.name, v.toFloat, v.sclSlope, v.notes)
	}
}

func TestDynamicPETGroupedByAcquisitionTime(t *testing.T) {
	// No Image Index, and numbered slice by slice (instance blocks would mix
	// frames): the acquisition time is what divides it.
	const nt, nz = 3, 4
	var files []niftiFile
	for z := 0; z < nz; z++ {
		for tt := 0; tt < nt; tt++ {
			tt, z := tt, z
			files = append(files, headerFile("6", z*nt+tt+1, float64(z)*2, func(f *niftiFile) {
				f.modality, f.seriesDesc = "PT", "PET Brain Dyn"
				f.timeSlices, f.nSlices = nt, nz
				f.seriesSec = 15 * 3600
				f.acqSec = f.seriesSec + float64(tt)*300
				f.acqTime = tmText(f.acqSec)
			}))
		}
	}
	plan := planNifti(files)
	if len(plan.volumes) != 1 || plan.volumes[0].volumes() != nt {
		t.Fatalf("plan %+v skipped %+v", plan.volumes, plan.skipped)
	}
	v := plan.volumes[0]
	for i, s := range v.slices {
		tt, z := i/nz, i%nz
		if want := z*nt + tt + 1; s.instance != want {
			t.Errorf("slice %d is instance %d, want %d", i, s.instance, want)
		}
	}
	if v.tStepSec != 300 {
		t.Errorf("pixdim[4] %v", v.tStepSec)
	}
}

func TestDynamicPETWithFramesMissingIsRefused(t *testing.T) {
	cases := []struct {
		name string
		keep func(t, z int) bool
		want string
	}{
		{"stopped early", func(t, z int) bool { return t < 2 || t == 2 && z < 2 },
			"it states 4 time frames of 4 slices, but frame 4 is missing and frame 3 has 2 of its 4 slices"},
		{"first frames missing", func(t, z int) bool { return t >= 2 },
			"it states 4 time frames of 4 slices, but frames 1–2 are missing"},
	}
	for _, c := range cases {
		var files []niftiFile
		for _, f := range dynamicPETFiles(4, 4, nil) {
			t0, z0 := (f.imageIndex-1)/4, (f.imageIndex-1)%4
			if c.keep(t0, z0) {
				files = append(files, f)
			}
		}
		plan := planNifti(files)
		if len(plan.volumes) != 0 || len(plan.skipped) != 1 || !plan.skipped[0].refused {
			t.Fatalf("%s: plan %+v skipped %+v", c.name, plan.volumes, plan.skipped)
		}
		if got := plan.skipped[0].reason; got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestFrameList(t *testing.T) {
	for _, c := range []struct {
		in   []int
		want string
	}{
		{[]int{3}, "frame 3"},
		{[]int{8, 1, 2, 3, 4, 5, 6, 7}, "frames 1–8"},
		{[]int{2, 5, 9, 10, 11}, "frames 2, 5 and 9–11"},
		{[]int{1, 2}, "frames 1–2"},
	} {
		if got := frameList(c.in); got != c.want {
			t.Errorf("frameList(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// diffusionFiles is a diffusion series at nz positions: a b = 0 set, one set
// per gradient direction at b = 1000, and an isotropic b = 1000 set.
func diffusionFiles(nz int, dirs []vec3, iso bool) []niftiFile {
	type set struct {
		b float64
		g vec3
	}
	sets := []set{{0, vec3{}}}
	for _, d := range dirs {
		sets = append(sets, set{1000, d})
	}
	if iso {
		sets = append(sets, set{1000, vec3{}})
	}
	var files []niftiFile
	inst := 0
	for _, s := range sets {
		for z := 0; z < nz; z++ {
			inst++
			s := s
			files = append(files, headerFile("301", inst, float64(z)*5, func(f *niftiFile) {
				f.seriesDesc = "DWI"
				f.epi = true
				f.trSec = 6.5
				b := s.b
				f.setTags.bValue = &b
				f.grad = s.g
				f.setTags.gradient = diffusionGradientText(s.g[:])
			}))
		}
	}
	return files
}

func TestDiffusionIsOneFourDFileWithIsotropicApart(t *testing.T) {
	plan := planNifti(diffusionFiles(5, []vec3{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}, true))
	if len(plan.volumes) != 2 || len(plan.skipped) != 0 {
		t.Fatalf("plan %d volumes, skipped %+v", len(plan.volumes), plan.skipped)
	}
	dwi, iso := plan.volumes[0], plan.volumes[1]
	if dwi.name != "301_DWI" || dwi.volumes() != 4 || dwi.fourth != "diffusion volumes" || dwi.trSec != 6.5 {
		t.Errorf("4-D: %q, %d %s, TR %v", dwi.name, dwi.volumes(), dwi.fourth, dwi.trSec)
	}
	if fmt.Sprint(dwi.bvals) != "[0 1000 1000 1000]" {
		t.Errorf("bvals %v", dwi.bvals)
	}
	// Rows reversed (dcm2niix's layout), determinant negative: y changes
	// sign, x does not.
	want := [][3]float64{{0, 0, 0}, {1, 0, 0}, {0, -1, 0}, {0, 0, 1}}
	for i, b := range dwi.bvecs {
		for j := range b {
			if math.Abs(b[j]-want[i][j]) > 1e-12 {
				t.Errorf("bvec %d = %v, want %v", i, b, want[i])
				break
			}
		}
	}
	if iso.name != "301_DWI_b1000_iso" || iso.volumes() != 1 || iso.bvals != nil || !strings.Contains(iso.label, "isotropic") {
		t.Errorf("isotropic: %q label %q, %d volumes, bvals %v", iso.name, iso.label, iso.volumes(), iso.bvals)
	}
}

func TestDiffusionWithoutDirectionsStaysThreeD(t *testing.T) {
	plan := planNifti(diffusionFiles(4, nil, true))
	if len(plan.volumes) != 2 {
		t.Fatalf("plan %d volumes, skipped %+v", len(plan.volumes), plan.skipped)
	}
	for i, want := range []string{"301_DWI_b0", "301_DWI_b1000"} {
		if v := plan.volumes[i]; v.name != want || v.volumes() != 1 || v.bvals != nil {
			t.Errorf("volume %d: %q, %d volumes, bvals %v", i, v.name, v.volumes(), v.bvals)
		}
	}
}

func TestFSLBvecFlipsXWhenTheDeterminantIsPositive(t *testing.T) {
	axes := [3]vec3{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}
	raw := rawStackAffine(axes[0], axes[1], axes[2], 1, 1, 1, vec3{})
	for _, c := range []struct {
		l    volumeLayout
		want [3]float64
	}{
		{flipYLayout, [3]float64{1, 0, 0}}, // det < 0
		{rawLayout, [3]float64{-1, 0, 0}},  // det > 0: FSL's x flip
	} {
		_, _, aff := c.l.apply(raw, [3]int{2, 2, 2}, [3]float64{1, 1, 1})
		if got := fslBvec(vec3{2, 0, 0}, axes, c.l, aff); got != c.want {
			t.Errorf("layout %+v: %v, want %v", c.l, got, c.want)
		}
	}
	if got := fslBvec(vec3{}, axes, flipYLayout, raw); got != [3]float64{} {
		t.Errorf("no direction gave %v", got)
	}
}

func TestFSLGradientFiles(t *testing.T) {
	bval, bvec := fslGradientFiles([]float64{0, 1000}, [][3]float64{{0, 0, 0}, {1, -1.600712e-9, math.Copysign(0, -1)}})
	if string(bval) != "0 1000\n" {
		t.Errorf("bval %q", bval)
	}
	if string(bvec) != "0 1\n0 -1.60071e-09\n0 0\n" {
		t.Errorf("bvec %q", bvec)
	}
}

func TestDicomTimes(t *testing.T) {
	for _, c := range []struct {
		in   string
		sec  float64
		bids string
	}{
		{"071657", 7*3600 + 16*60 + 57, "07:16:57"},
		{"071656.999982", 7*3600 + 16*60 + 56.999982, "07:16:56.999982"},
		{"124736.911", 12*3600 + 47*60 + 36.911, "12:47:36.911000"},
		{"12:47:36", 12*3600 + 47*60 + 36, "12:47:36"},
		{"1247", 12*3600 + 47*60, ""},
		{"", math.NaN(), ""},
		{"ab0000", math.NaN(), ""},
	} {
		got := dicomTimeSeconds(c.in)
		same := math.IsNaN(c.sec) && math.IsNaN(got) || !math.IsNaN(got) && math.Abs(got-c.sec) < 1e-9
		if !same {
			t.Errorf("dicomTimeSeconds(%q) = %v, want %v", c.in, got, c.sec)
		}
		if b := bidsTime(c.in); b != c.bids {
			t.Errorf("bidsTime(%q) = %q, want %q", c.in, b, c.bids)
		}
	}
	if got := sinceSeriesStart(30, 86390); got != 40 {
		t.Errorf("across midnight: %v", got)
	}
}

// identifyingValues are what a sidecar must never carry, whatever the header
// holds.
var identifyingValues = map[tag.Tag]string{
	tag.PatientName:            "DOE^JANE",
	tag.PatientID:              "MRN0012345",
	tag.PatientBirthDate:       "19600101",
	tag.OtherPatientIDs:        "ALT0099",
	tag.StudyDate:              "20240102",
	tag.SeriesDate:             "20240103",
	tag.AcquisitionDate:        "20240104",
	tag.ContentDate:            "20240105",
	tag.AccessionNumber:        "ACC98765",
	tag.ReferringPhysicianName: "SMITH^JOHN",
	tag.OperatorsName:          "TECH^TINA",
	tag.InstitutionAddress:     "1 Main Street",
	tag.StudyID:                "STUDY777",
	tag.StudyInstanceUID:       "1.2.840.99999.1",
	tag.SeriesInstanceUID:      "1.2.840.99999.2",
	tag.SOPInstanceUID:         "1.2.840.99999.3",
	tag.FrameOfReferenceUID:    "1.2.840.99999.4",
}

func sidecarDataset(t *testing.T, extra ...*sdicom.Element) *sdicom.Dataset {
	t.Helper()
	var elems []*sdicom.Element
	for tg, v := range identifyingValues {
		elems = append(elems, mustTestElement(t, tg, []string{v}))
	}
	elems = append(elems, extra...)
	ds := &sdicom.Dataset{Elements: elems}
	sortElementsByTag(ds)
	return ds
}

func decodeSidecar(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, raw)
	}
	for _, v := range identifyingValues {
		if bytes.Contains(raw, []byte(v)) {
			t.Errorf("sidecar carries %q:\n%s", v, raw)
		}
	}
	return m
}

func TestSidecarMR(t *testing.T) {
	ds := sidecarDataset(t,
		mustTestElement(t, tag.Modality, []string{"MR"}),
		mustTestElement(t, tag.MagneticFieldStrength, []string{"3"}),
		mustTestElement(t, tag.Manufacturer, []string{"Philips"}),
		mustTestElement(t, tag.InstitutionName, []string{"Hospital <North> & Co"}),
		mustTestElement(t, tag.StationName, []string{"MR3"}),
		mustTestElement(t, tag.PatientWeight, []string{"70.5"}),
		mustTestElement(t, tag.PatientSize, []string{"1.75"}),
		mustTestElement(t, tag.SoftwareVersions, []string{"5.7.1", "5.7.1.5"}),
		mustTestElement(t, tag.StudyDescription, []string{"MRI BRAIN"}),
		mustTestElement(t, tag.SeriesDescription, []string{"DWI"}),
		mustTestElement(t, tag.ImageType, []string{"ORIGINAL", "PRIMARY", "M"}),
		mustTestElement(t, tag.SeriesNumber, []string{"301"}),
		mustTestElement(t, tag.SeriesTime, []string{"090400"}),
		mustTestElement(t, tag.AcquisitionTime, []string{"090500"}),
		mustTestElement(t, tag.EchoTime, []string{"84.453"}),
		mustTestElement(t, tag.RepetitionTime, []string{"6500"}),
		mustTestElement(t, tag.InPlanePhaseEncodingDirection, []string{"COL"}),
		mustTestElement(t, tag.ImageOrientationPatient, []string{"1", "0", "0", "0", "1", "0"}),
	)
	v := &niftiVolume{layout: flipYLayout, acqTime: "090443.02"}
	m := decodeSidecar(t, niftiSidecarJSON(ds, v))
	want := map[string]any{
		"Modality": "MR", "MagneticFieldStrength": 3.0, "Manufacturer": "Philips",
		"InstitutionName": "Hospital <North> & Co", "StationName": "MR3",
		"PatientWeight": 70.5, "PatientSize": 1.75, "SoftwareVersions": `5.7.1\5.7.1.5`,
		"StudyDescription": "MRI BRAIN", "SeriesDescription": "DWI", "SeriesNumber": 301.0,
		"SeriesTime": "09:04:00", "AcquisitionTime": "09:04:43.020000",
		"EchoTime": 0.084453, "RepetitionTime": 6.5, "PhaseEncodingAxis": "j",
		"InPlanePhaseEncodingDirectionDICOM": "COL", "ConversionSoftware": "dicomqr",
		"ConversionSoftwareVersion": version,
	}
	for k, w := range want {
		if fmt.Sprint(m[k]) != fmt.Sprint(w) {
			t.Errorf("%s = %v, want %v", k, m[k], w)
		}
	}
	if fmt.Sprint(m["ImageType"]) != "[ORIGINAL PRIMARY M]" || fmt.Sprint(m["ImageOrientationPatientDICOM"]) != "[1 0 0 0 1 0]" {
		t.Errorf("arrays %v %v", m["ImageType"], m["ImageOrientationPatientDICOM"])
	}
	for _, k := range []string{"TracerName", "FrameTimesStart", "XRayTubeCurrent"} {
		if _, ok := m[k]; ok {
			t.Errorf("an MR sidecar has %s", k)
		}
	}
}

// rwvMapping is a Real World Value Mapping Sequence of one item.
func rwvMapping(t *testing.T, slope, inter float64) *sdicom.Element {
	t.Helper()
	return mustTestElement(t, tag.RealWorldValueMappingSequence, [][]*sdicom.Element{{
		mustTestElement(t, tag.LUTLabel, []string{"Philips"}),
		mustTestElement(t, tag.RealWorldValueIntercept, []float64{inter}),
		mustTestElement(t, tag.RealWorldValueSlope, []float64{slope}),
	}})
}

// TestPhilipsRealWorldScaling holds dcm2niix's rule: on a Philips image the
// Real World Value slope stands in for a rescale slope that is 1 or absent,
// the intercept for one that is 0 or absent, and a stated rescale wins.
func TestPhilipsRealWorldScaling(t *testing.T) {
	str := func(tg tag.Tag, v string) *sdicom.Element { return mustTestElement(t, tg, []string{v}) }
	philips := str(tag.Manufacturer, "Philips Medical Systems")
	cases := []struct {
		name             string
		elems            []*sdicom.Element
		slope, intercept float64
	}{
		{"MR with no rescale takes the mapping (the sample DWI)",
			[]*sdicom.Element{philips, rwvMapping(t, 0.9858363858363859, 0)}, 0.9858363858363859, 0},
		{"rescale of 1 and 0 gives way to the mapping",
			[]*sdicom.Element{philips, str(tag.RescaleSlope, "1"), str(tag.RescaleIntercept, "0"), rwvMapping(t, 0.5, 10)}, 0.5, 10},
		{"a stated intercept wins (the CT key images)",
			[]*sdicom.Element{philips, str(tag.RescaleSlope, "1"), str(tag.RescaleIntercept, "-8192"), rwvMapping(t, 1, 24576)}, 1, -8192},
		{"a stated slope wins, the intercept still fills in",
			[]*sdicom.Element{philips, str(tag.RescaleSlope, "2.5"), rwvMapping(t, 0.9, 3)}, 2.5, 3},
		{"a zero mapping slope is no scaling",
			[]*sdicom.Element{philips, rwvMapping(t, 0, 7)}, 1, 0},
		{"an unset mapping slope is no scaling",
			[]*sdicom.Element{philips, rwvMapping(t, 1e39, 7)}, 1, 0},
		{"another maker's mapping is not read",
			[]*sdicom.Element{str(tag.Manufacturer, "SIEMENS"), rwvMapping(t, 0.5, 10)}, 1, 0},
		{"no Manufacturer, no mapping read",
			[]*sdicom.Element{rwvMapping(t, 0.5, 10)}, 1, 0},
	}
	for _, c := range cases {
		ds := &sdicom.Dataset{Elements: c.elems}
		sortElementsByTag(ds)
		var f niftiFile
		f.fromHeader(ds)
		if f.slope != c.slope || f.inter != c.intercept {
			t.Errorf("%s: slope %v intercept %v, want %v %v", c.name, f.slope, f.inter, c.slope, c.intercept)
		}
	}
}

// TestSidecarPhilipsRWV: a Philips sidecar records the mapping, as dcm2niix's
// does, and another maker's does not.
func TestSidecarPhilipsRWV(t *testing.T) {
	for _, maker := range []string{"Philips Medical Systems", "SIEMENS"} {
		ds := sidecarDataset(t,
			mustTestElement(t, tag.Modality, []string{"MR"}),
			mustTestElement(t, tag.Manufacturer, []string{maker}),
			mustTestElement(t, tag.AcquisitionNumber, []string{"3"}),
			rwvMapping(t, 0.9858363858363859, 0),
		)
		raw := niftiSidecarJSON(ds, &niftiVolume{layout: flipYLayout})
		m := decodeSidecar(t, raw)
		slope, hasSlope := m["PhilipsRWVSlope"]
		inter, hasInter := m["PhilipsRWVIntercept"]
		if maker == "SIEMENS" {
			if hasSlope || hasInter {
				t.Errorf("a %s sidecar has the Philips mapping:\n%s", maker, raw)
			}
			continue
		}
		if fmt.Sprint(slope) != "0.985836385836" || fmt.Sprint(inter) != "0" {
			t.Errorf("PhilipsRWVSlope %v, PhilipsRWVIntercept %v:\n%s", slope, inter, raw)
		}
		// dcm2niix's place for them: straight after AcquisitionNumber.
		if !bytes.Contains(raw, []byte("\"AcquisitionNumber\": 3,\n\t\"PhilipsRWVSlope\"")) {
			t.Errorf("mapping not after AcquisitionNumber:\n%s", raw)
		}
	}
}

func TestSidecarPETFrames(t *testing.T) {
	ds := sidecarDataset(t,
		mustTestElement(t, tag.Modality, []string{"PT"}),
		mustTestElement(t, tag.Units, []string{"BQML"}),
		mustTestElement(t, tag.DecayCorrection, []string{"START"}),
		mustTestElement(t, tag.RadiopharmaceuticalInformationSequence, [][]*sdicom.Element{{
			mustTestElement(t, tag.Radiopharmaceutical, []string{"Fluorodeoxyglucose"}),
			mustTestElement(t, tag.RadionuclideTotalDose, []string{"361120000"}),
			mustTestElement(t, tag.RadionuclideHalfLife, []string{"6586.2"}),
			mustTestElement(t, tag.RadionuclideCodeSequence, [][]*sdicom.Element{{
				mustTestElement(t, tag.CodeMeaning, []string{"^18^Fluorine"}),
			}}),
		}}),
	)
	v := &niftiVolume{layout: flipYLayout, timing: []niftiFrameTiming{
		{start: 0, dur: 45, ref: 22.5, decay: 1.00237, scatter: math.NaN()},
		{start: 326, dur: 45, ref: 348.5, decay: 1.03736, scatter: math.NaN()},
	}}
	m := decodeSidecar(t, niftiSidecarJSON(ds, v))
	for k, w := range map[string]string{
		"Units": "Bq/mL", "DecayCorrection": "START", "ImageDecayCorrected": "true",
		"TracerName": "Fluorodeoxyglucose", "TracerRadionuclide": "18Fluorine",
		"InjectedRadioactivity": "361.12", "InjectedRadioactivityUnits": "MBq", "RadionuclideHalfLife": "6586.2",
		"FrameTimesStart": "[0 326]", "FrameDuration": "[45 45]", "FrameReferenceTime": "[22.5 348.5]",
		"DecayCorrectionFactor": "[1.00237 1.03736]", "ScanStart": "0", "ImageDecayCorrectionTime": "0",
	} {
		if got := fmt.Sprint(m[k]); got != w {
			t.Errorf("%s = %s, want %s", k, got, w)
		}
	}
	if _, ok := m["ScatterFraction"]; ok {
		t.Error("ScatterFraction written though no frame has it")
	}
}

// ── End to end ────────────────────────────────────────────────────────────────

func TestDynamicPETWritesFourDWithSidecar(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	const nt, nz = 2, 3
	for tt := 0; tt < nt; tt++ {
		for z := 0; z < nz; z++ {
			idx := tt*nz + z + 1
			writeSliceFixture(t, filepath.Join(src, fmt.Sprintf("i%d.dcm", idx)), sliceFixture{
				series: "1.2.3.15", desc: "PET Dyn", number: "15", modality: "PT", instance: idx,
				iop: [6]float64{1, 0, 0, 0, 1, 0}, ipp: [3]float64{0, 0, float64(z) * 3},
				rows: 1, cols: 2, bitsStored: 16, highBit: 15, slope: "0.5", intercept: "0",
				samples: []uint16{uint16(100*tt + 10*z), uint16(100*tt + 10*z + 1)},
				extra: []*sdicom.Element{
					mustTestElement(t, tag.NumberOfTimeSlices, []int{nt}),
					mustTestElement(t, tag.NumberOfSlices, []int{nz}),
					mustTestElement(t, tag.ImageIndex, []int{idx}),
					mustTestElement(t, tag.SeriesTime, []string{"100000"}),
					mustTestElement(t, tag.AcquisitionTime, []string{tmText(36000 + float64(tt)*60)}),
					mustTestElement(t, tag.ActualFrameDuration, []string{"60000"}),
					mustTestElement(t, tag.FrameReferenceTime, []string{fmt.Sprint(30000 + 60000*tt)}),
					mustTestElement(t, tag.Units, []string{"BQML"}),
					mustTestElement(t, tag.PatientName, []string{"DOE^JANE"}),
				},
			})
		}
	}
	plan := planFolder(t, src)
	if len(plan.volumes) != 1 || len(plan.skipped) != 0 {
		t.Fatalf("plan %+v skipped %+v", plan.volumes, plan.skipped)
	}
	v := plan.volumes[0]
	res := runNiftiConversion(context.Background(), plan, out, niftiRunOptions{gz: true, sidecar: true}, nil, func() {})
	if res.written != 1 || len(res.failed) != 0 {
		t.Fatalf("%+v", res)
	}
	r := readNiftiBack(t, filepath.Join(out, v.name+".nii.gz"))
	if r.dims != [8]int16{4, 2, 1, nz, nt, 1, 1, 1} || r.pixdim[4] != 60 || r.slope != 0.5 || r.datatype != 512 {
		t.Errorf("dims %v pixdim %v slope %v datatype %d", r.dims, r.pixdim, r.slope, r.datatype)
	}
	for tt := 0; tt < nt; tt++ {
		for z := 0; z < nz; z++ {
			for i := 0; i < 2; i++ {
				off := 2 * ((tt*nz+z)*2 + i)
				if got, want := binary.LittleEndian.Uint16(r.data[off:]), uint16(100*tt+10*z+i); got != want {
					t.Errorf("t%d z%d i%d = %d, want %d", tt, z, i, got, want)
				}
			}
		}
	}
	raw, err := os.ReadFile(filepath.Join(out, v.name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	m := decodeSidecar(t, raw)
	if fmt.Sprint(m["FrameTimesStart"]) != "[0 60]" || fmt.Sprint(m["FrameDuration"]) != "[60 60]" || m["Units"] != "Bq/mL" {
		t.Errorf("sidecar timing %v %v units %v", m["FrameTimesStart"], m["FrameDuration"], m["Units"])
	}
}

func TestDiffusionWritesGradientFilesAndCleansUpOnFailure(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	dirs := [][3]float64{{0, 0, 0}, {1, 0, 0}, {0, 1, 0}}
	inst := 0
	for s, g := range dirs {
		for z := 0; z < 2; z++ {
			inst++
			b := 1000.0
			if s == 0 {
				b = 0
			}
			writeSliceFixture(t, filepath.Join(src, fmt.Sprintf("d%d.dcm", inst)), sliceFixture{
				series: "1.2.3.301", desc: "DWI", number: "301", modality: "MR", instance: inst,
				iop: [6]float64{1, 0, 0, 0, 1, 0}, ipp: [3]float64{0, 0, float64(z) * 5},
				rows: 1, cols: 2, bitsStored: 12, highBit: 11, samples: []uint16{uint16(inst), 7},
				extra: []*sdicom.Element{
					mustTestElement(t, tag.DiffusionBValue, []float64{b}),
					mustTestElement(t, tag.DiffusionGradientOrientation, []float64{g[0], g[1], g[2]}),
					mustTestElement(t, tag.RepetitionTime, []string{"6500"}),
				},
			})
		}
	}
	plan := planFolder(t, src)
	if len(plan.volumes) != 1 || plan.volumes[0].volumes() != 3 {
		t.Fatalf("plan %+v skipped %+v", plan.volumes, plan.skipped)
	}
	v := plan.volumes[0]
	res := runNiftiConversion(context.Background(), plan, out, niftiRunOptions{}, nil, func() {})
	if res.written != 1 {
		t.Fatalf("%+v", res)
	}
	bval, _ := os.ReadFile(filepath.Join(out, v.name+".bval"))
	bvec, _ := os.ReadFile(filepath.Join(out, v.name+".bvec"))
	if string(bval) != "0 1000 1000\n" || string(bvec) != "0 1 0\n0 0 -1\n0 0 0\n" {
		t.Errorf("bval %q bvec %q", bval, bvec)
	}
	if _, err := os.Stat(filepath.Join(out, v.name+".json")); err == nil {
		t.Error("a sidecar was written with the sidecar off")
	}
	r := readNiftiBack(t, filepath.Join(out, v.name+".nii"))
	if r.dims[0] != 4 || r.dims[4] != 3 || r.pixdim[4] != 6.5 {
		t.Errorf("dims %v pixdim %v", r.dims, r.pixdim)
	}

	// A source image gone by the time of the run: the volume fails and
	// leaves nothing — no voxels, no companions.
	out2 := t.TempDir()
	if err := os.Remove(filepath.Join(src, "d4.dcm")); err != nil {
		t.Fatal(err)
	}
	res = runNiftiConversion(context.Background(), plan, out2, niftiRunOptions{gz: true, sidecar: true}, nil, func() {})
	if res.written != 0 || len(res.failed) != 1 {
		t.Fatalf("%+v", res)
	}
	if entries, _ := os.ReadDir(out2); len(entries) != 0 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("left behind: %v", names)
	}
}
