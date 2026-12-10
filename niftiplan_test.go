package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdicom "github.com/suyashkumar/dicom"
	"github.com/suyashkumar/dicom/pkg/frame"
	"github.com/suyashkumar/dicom/pkg/tag"
	"github.com/suyashkumar/dicom/pkg/uid"
)

// sliceFixture is one synthetic single-frame greyscale slice.
type sliceFixture struct {
	series, desc, number string
	modality             string
	instance             int
	iop                  [6]float64
	ipp                  [3]float64
	rows, cols           int
	bitsStored, highBit  int
	signed               bool
	slope, intercept     string
	samples              []uint16 // rows × cols, row-major
	extra                []*sdicom.Element
}

func dsText(v float64) string { return fmt.Sprintf("%g", v) }

func writeSliceFixture(t *testing.T, path string, fx sliceFixture) {
	t.Helper()
	nf := frame.NewNativeFrame[uint16](16, fx.rows, fx.cols, fx.rows*fx.cols, 1)
	copy(nf.RawData, fx.samples)
	pd, err := sdicom.NewElement(tag.PixelData, sdicom.PixelDataInfo{Frames: []*frame.Frame{{NativeData: nf}}})
	if err != nil {
		t.Fatal(err)
	}
	pixelRep := 0
	if fx.signed {
		pixelRep = 1
	}
	sop := fmt.Sprintf("1.2.3.%s.%d", strings.ReplaceAll(fx.series, ".", ""), fx.instance)
	iop := make([]string, 6)
	for i, v := range fx.iop {
		iop[i] = dsText(v)
	}
	elems := []*sdicom.Element{
		mustTestElement(t, tag.MediaStorageSOPClassUID, []string{"1.2.840.10008.5.1.4.1.1.2"}),
		mustTestElement(t, tag.MediaStorageSOPInstanceUID, []string{sop}),
		mustTestElement(t, tag.TransferSyntaxUID, []string{uid.ExplicitVRLittleEndian}),
		mustTestElement(t, tag.SOPClassUID, []string{"1.2.840.10008.5.1.4.1.1.2"}),
		mustTestElement(t, tag.SOPInstanceUID, []string{sop}),
		mustTestElement(t, tag.Modality, []string{fx.modality}),
		mustTestElement(t, tag.SeriesDescription, []string{fx.desc}),
		mustTestElement(t, tag.SeriesInstanceUID, []string{fx.series}),
		mustTestElement(t, tag.SeriesNumber, []string{fx.number}),
		mustTestElement(t, tag.InstanceNumber, []string{fmt.Sprint(fx.instance)}),
		mustTestElement(t, tag.ImagePositionPatient, []string{dsText(fx.ipp[0]), dsText(fx.ipp[1]), dsText(fx.ipp[2])}),
		mustTestElement(t, tag.ImageOrientationPatient, iop),
		mustTestElement(t, tag.SamplesPerPixel, []int{1}),
		mustTestElement(t, tag.PhotometricInterpretation, []string{"MONOCHROME2"}),
		mustTestElement(t, tag.Rows, []int{fx.rows}),
		mustTestElement(t, tag.Columns, []int{fx.cols}),
		mustTestElement(t, tag.PixelSpacing, []string{"0.5", "0.75"}),
		mustTestElement(t, tag.BitsAllocated, []int{16}),
		mustTestElement(t, tag.BitsStored, []int{fx.bitsStored}),
		mustTestElement(t, tag.HighBit, []int{fx.highBit}),
		mustTestElement(t, tag.PixelRepresentation, []int{pixelRep}),
		pd,
	}
	if fx.slope != "" {
		elems = append(elems,
			mustTestElement(t, tag.RescaleIntercept, []string{fx.intercept}),
			mustTestElement(t, tag.RescaleSlope, []string{fx.slope}))
	}
	elems = append(elems, fx.extra...)
	ds := sdicom.Dataset{Elements: elems}
	sortElementsByTag(&ds)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := sdicom.Write(f, ds, sdicom.SkipVRVerification(), sdicom.SkipValueTypeVerification()); err != nil {
		t.Fatal(err)
	}
}

// readNiftiBack reads a written volume: its header fields and voxel bytes.
type niftiReadBack struct {
	dims     [8]int16
	datatype int16
	bitpix   int16
	pixdim   [8]float32
	vox      float32
	slope    float32
	inter    float32
	units    byte
	descrip  string
	qcode    int16
	scode    int16
	srow     [3][4]float32
	magic    string
	data     []byte
}

func readNiftiBack(t *testing.T, path string) niftiReadBack {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(path, ".gz") {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if raw, err = io.ReadAll(zr); err != nil {
			t.Fatal(err)
		}
	}
	le := binary.LittleEndian
	f32 := func(off int) float32 { return math.Float32frombits(le.Uint32(raw[off:])) }
	if got := le.Uint32(raw); got != 348 {
		t.Fatalf("sizeof_hdr %d", got)
	}
	var r niftiReadBack
	for i := range r.dims {
		r.dims[i] = int16(le.Uint16(raw[40+2*i:]))
	}
	r.datatype = int16(le.Uint16(raw[70:]))
	r.bitpix = int16(le.Uint16(raw[72:]))
	for i := range r.pixdim {
		r.pixdim[i] = f32(76 + 4*i)
	}
	r.vox, r.slope, r.inter = f32(108), f32(112), f32(116)
	r.units = raw[123]
	r.descrip = strings.TrimRight(string(raw[148:228]), "\x00")
	r.qcode, r.scode = int16(le.Uint16(raw[252:])), int16(le.Uint16(raw[254:]))
	for row := 0; row < 3; row++ {
		for col := 0; col < 4; col++ {
			r.srow[row][col] = f32(280 + 16*row + 4*col)
		}
	}
	r.magic = string(raw[344:348])
	if !bytes.Equal(raw[348:352], []byte{0, 0, 0, 0}) {
		t.Errorf("extension flag %v", raw[348:352])
	}
	r.data = raw[352:]
	return r
}

func planFolder(t *testing.T, dir string) niftiPlan {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range entries {
		paths = append(paths, filepath.Join(dir, e.Name()))
	}
	files := readNiftiFiles(context.Background(), paths, nil)
	return planNifti(files)
}

func TestNiftiEndToEndCTStack(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	const rows, cols = 2, 3
	// Written out of order: the planner must sort by position.
	for _, inst := range []int{3, 1, 4, 2} {
		samples := make([]uint16, rows*cols)
		for i := range samples {
			samples[i] = uint16(inst*100 + i)
		}
		if inst == 2 {
			samples[0] |= 0x1000 // an overlay bit above the 12 stored
		}
		writeSliceFixture(t, filepath.Join(src, fmt.Sprintf("s%d.dcm", inst)), sliceFixture{
			series: "1.2.3.4", desc: "Arterial 3.0", number: "4", modality: "CT", instance: inst,
			iop: [6]float64{1, 0, 0, 0, 1, 0}, ipp: [3]float64{-10, -20, float64(inst-1) * 2.5},
			rows: rows, cols: cols, bitsStored: 12, highBit: 11, slope: "1", intercept: "-1024",
			samples: samples,
		})
	}
	plan := planFolder(t, src)
	if len(plan.volumes) != 1 || len(plan.skipped) != 0 {
		t.Fatalf("plan: %d volumes, skipped %+v", len(plan.volumes), plan.skipped)
	}
	v := plan.volumes[0]
	if v.name != "4_Arterial_3.0" || v.dtype != niftiInt16 || v.sclInter != -1024 || v.sclSlope != 1 {
		t.Fatalf("volume %q %s slope %v inter %v", v.name, v.dtype.name, v.sclSlope, v.sclInter)
	}

	for _, gz := range []bool{false, true} {
		res := runNiftiConversion(context.Background(), plan, out, niftiRunOptions{gz: gz}, nil, func() {})
		if res.written != 1 || len(res.failed) != 0 {
			t.Fatalf("gz=%v: %+v", gz, res)
		}
		r := readNiftiBack(t, filepath.Join(out, v.name+niftiExt(gz)))
		if r.magic != "n+1\x00" || r.vox != 352 || r.units != 10 || r.qcode != 1 || r.scode != 1 {
			t.Errorf("header: magic %q vox %v units %d codes %d/%d", r.magic, r.vox, r.units, r.qcode, r.scode)
		}
		if r.dims != [8]int16{3, cols, rows, 4, 1, 1, 1, 1} || r.datatype != 4 || r.bitpix != 16 {
			t.Errorf("dims %v datatype %d bitpix %d", r.dims, r.datatype, r.bitpix)
		}
		if r.pixdim[0] != -1 || r.pixdim[1] != 0.75 || r.pixdim[2] != 0.5 || r.pixdim[3] != 2.5 {
			t.Errorf("pixdim %v (column spacing first: PixelSpacing is row\\column)", r.pixdim)
		}
		if r.slope != 1 || r.inter != -1024 || r.descrip != "dicomqr "+version {
			t.Errorf("scaling %v/%v descrip %q", r.slope, r.inter, r.descrip)
		}
		// dcm2niix's flipped rows: voxel (i, 0, k) is the slice's last row.
		wantSrow := [3][4]float32{{-0.75, 0, 0, 10}, {0, 0.5, 0, 20 - 0.5}, {0, 0, 2.5, 0}}
		if r.srow != wantSrow {
			t.Errorf("srow %v, want %v", r.srow, wantSrow)
		}
		if len(r.data) != rows*cols*4*2 {
			t.Fatalf("data %d bytes", len(r.data))
		}
		for k := 0; k < 4; k++ {
			inst := k + 1
			for j := 0; j < rows; j++ {
				for i := 0; i < cols; i++ {
					srcRow := rows - 1 - j
					want := int16(inst*100 + srcRow*cols + i)
					got := int16(binary.LittleEndian.Uint16(r.data[2*((k*rows+j)*cols+i):]))
					if got != want {
						t.Errorf("gz=%v voxel (%d,%d,%d) = %d, want %d", gz, i, j, k, got, want)
					}
				}
			}
		}
	}
	// Nothing but the finished files: no temporary left behind.
	entries, _ := os.ReadDir(out)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".partial") {
			t.Errorf("left %s", e.Name())
		}
	}
}

func TestNiftiVaryingRescaleWritesFloat32(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	for inst := 1; inst <= 3; inst++ {
		writeSliceFixture(t, filepath.Join(src, fmt.Sprintf("s%d.dcm", inst)), sliceFixture{
			series: "1.2.3.5", desc: "PET", number: "3", modality: "PT", instance: inst,
			iop: [6]float64{1, 0, 0, 0, 1, 0}, ipp: [3]float64{0, 0, float64(inst) * 3},
			rows: 1, cols: 2, bitsStored: 16, highBit: 15, slope: dsText(float64(inst) * 0.5), intercept: "0",
			samples: []uint16{10, 60000},
		})
	}
	plan := planFolder(t, src)
	if len(plan.volumes) != 1 || !plan.volumes[0].toFloat || plan.volumes[0].dtype != niftiFloat32 {
		t.Fatalf("plan %+v", plan.volumes)
	}
	if res := runNiftiConversion(context.Background(), plan, out, niftiRunOptions{}, nil, func() {}); res.written != 1 {
		t.Fatalf("%+v", res)
	}
	r := readNiftiBack(t, filepath.Join(out, plan.volumes[0].name+".nii"))
	if r.slope != 1 || r.inter != 0 || r.datatype != 16 {
		t.Errorf("scaling %v/%v datatype %d", r.slope, r.inter, r.datatype)
	}
	for k := 0; k < 3; k++ {
		for i, raw := range []float32{10, 60000} {
			got := math.Float32frombits(binary.LittleEndian.Uint32(r.data[4*(k*2+i):]))
			if want := raw * float32(k+1) * 0.5; got != want {
				t.Errorf("slice %d voxel %d = %v, want %v", k, i, got, want)
			}
		}
	}
}

func TestNiftiNMReconWithNegativeSpacing(t *testing.T) {
	if !jpeg2000Available {
		t.Skip("built without the openjpeg tag")
	}
	src, out := t.TempDir(), t.TempDir()
	path := writeJ2KFixture(t, src, j2kFixtureOpts{name: "recon.dcm", tsUID: tsJPEG2000LL, frames: 3})
	ds, err := safeParseFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Make it a reconstructed SPECT: geometry in the Detector Information
	// Sequence, frames stepping 4 mm the *negative* way along r × c.
	ds.Elements = append(ds.Elements,
		mustTestElement(t, tag.Modality, []string{"NM"}),
		mustTestElement(t, tag.SeriesInstanceUID, []string{"1.2.3.6"}),
		mustTestElement(t, tag.SeriesNumber, []string{"1000"}),
		mustTestElement(t, tag.SeriesDescription, []string{"mu-map"}),
		mustTestElement(t, tag.ImageType, []string{"ORIGINAL", "PRIMARY", "RECON TOMO", "EMISSION"}),
		mustTestElement(t, tag.PixelSpacing, []string{"4", "4"}),
		mustTestElement(t, tag.SpacingBetweenSlices, []string{"-4"}),
		mustTestElement(t, tag.SliceVector, []int{1, 2, 3}),
		mustTestElement(t, tag.DetectorInformationSequence, [][]*sdicom.Element{{
			mustTestElement(t, tag.ImagePositionPatient, []string{"-14", "-14", "100"}),
			mustTestElement(t, tag.ImageOrientationPatient, []string{"1", "0", "0", "0", "1", "0"}),
		}}),
	)
	sortElementsByTag(&ds)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := sdicom.Write(f, ds, sdicom.SkipVRVerification(), sdicom.SkipValueTypeVerification()); err != nil {
		t.Fatal(err)
	}
	f.Close()

	plan := planFolder(t, src)
	if len(plan.volumes) != 1 {
		t.Fatalf("plan: %+v skipped %+v", plan.volumes, plan.skipped)
	}
	v := plan.volumes[0]
	// Frames run downwards from z = 100: the lowest is the last frame, and
	// the volume starts there.
	if v.slices[0].frame != 2 || v.slices[2].frame != 0 {
		t.Errorf("slice order by frame: %d %d %d", v.slices[0].frame, v.slices[1].frame, v.slices[2].frame)
	}
	if v.aff[2][3] != 92 || v.aff[2][2] != 4 {
		t.Errorf("z origin %v, z step %v; want 92 and +4", v.aff[2][3], v.aff[2][2])
	}
	if res := runNiftiConversion(context.Background(), plan, out, niftiRunOptions{gz: true}, nil, func() {}); res.written != 1 {
		t.Fatalf("%+v", res)
	}
	r := readNiftiBack(t, filepath.Join(out, v.name+".nii.gz"))
	if r.dims[1] != 8 || r.dims[2] != 8 || r.dims[3] != 3 || r.datatype != 2 {
		t.Fatalf("dims %v datatype %d", r.dims, r.datatype)
	}
	// Each frame is the ramp: row-flipped, voxel (i, j) is ramp row 7-j.
	ramp := decodedRamp8(t)
	for j := 0; j < 8; j++ {
		for i := 0; i < 8; i++ {
			if got, want := r.data[j*8+i], ramp[(7-j)*8+i]; got != want {
				t.Fatalf("voxel (%d,%d) = %d, want %d", i, j, got, want)
			}
		}
	}
}

func decodedRamp8(t *testing.T) []byte {
	t.Helper()
	_, _, _, _, _, samples, err := decodeJPEG2000(ramp8J2K)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, len(samples))
	for i, s := range samples {
		out[i] = byte(s)
	}
	return out
}

// ── Planning from headers ─────────────────────────────────────────────────────

// headerFile is a planner input without a file behind it.
func headerFile(series string, inst int, z float64, mod func(f *niftiFile)) niftiFile {
	f := niftiFile{
		path: fmt.Sprintf("%s-%d", series, inst), sop: fmt.Sprintf("%s.%d", series, inst),
		seriesUID: series, modality: "MR", seriesDesc: "Series " + series, seriesNumber: series,
		instance: inst, frames: 1, rows: 4, cols: 4, spp: 1, bitsAlloc: 16, bitsStored: 12, highBit: 11,
		photometric: "MONOCHROME2", ts: tsExplicitVRLE, geometry: true,
		r: vec3{1, 0, 0}, c: vec3{0, 1, 0}, ipp: vec3{0, 0, z}, dRow: 1, dCol: 1, slope: 1,
		acqSec: math.NaN(), seriesSec: math.NaN(), frameRefMs: math.NaN(), frameDurMs: math.NaN(),
		decayFactor: math.NaN(), scatterFraction: math.NaN(),
	}
	f.setTags.instance = inst
	if mod != nil {
		mod(&f)
	}
	return f
}

func TestNiftiPlanSplitsEchoesIntoFiles(t *testing.T) {
	var files []niftiFile
	for echo := 1; echo <= 2; echo++ {
		for i := 0; i < 5; i++ {
			e := echo
			files = append(files, headerFile("5", (echo-1)*5+i+1, float64(i)*3, func(f *niftiFile) {
				f.seriesDesc = "In Out Phase BH"
				f.setTags.echo = &e
			}))
		}
	}
	plan := planNifti(files)
	if len(plan.volumes) != 2 {
		t.Fatalf("%d volumes, skipped %+v", len(plan.volumes), plan.skipped)
	}
	if plan.volumes[0].name != "5_In_Out_Phase_BH_e1" || plan.volumes[1].name != "5_In_Out_Phase_BH_e2" {
		t.Errorf("names %q %q", plan.volumes[0].name, plan.volumes[1].name)
	}
	for _, v := range plan.volumes {
		if len(v.slices) != 5 {
			t.Errorf("%s has %d slices", v.name, len(v.slices))
		}
	}
}

func TestNiftiPlanRefusesAndSkips(t *testing.T) {
	var files []niftiFile
	// A bolus monitor: eight images at one position — refused.
	for i := 1; i <= 8; i++ {
		files = append(files, headerFile("15", i, 0, nil))
	}
	// A single topogram — skipped.
	files = append(files, headerFile("1", 1, 0, nil))
	// A colour capture — skipped.
	files = append(files, headerFile("600", 1, 0, func(f *niftiFile) { f.spp = 3; f.photometric = "RGB" }))
	// A stack with a slice missing — refused.
	for i, z := range []float64{0, 3, 6, 12, 15} {
		files = append(files, headerFile("7", i+1, z, nil))
	}
	// A tilted stack — refused.
	for i := 0; i < 4; i++ {
		files = append(files, headerFile("8", i+1, float64(i)*3, func(f *niftiFile) { f.ipp[1] = float64(i) * 0.5 }))
	}
	plan := planNifti(files)
	if len(plan.volumes) != 0 {
		t.Fatalf("%d volumes planned: %s", len(plan.volumes), plan.volumes[0].name)
	}
	want := map[string]string{
		"Series 15 (15)":   "its 8 images are all at one slice position",
		"Series 1 (1)":     "a single image, not a volume",
		"Series 600 (600)": "colour images are not converted",
		"Series 7 (7)":     "it has a slice missing",
		"Series 8 (8)":     "gantry tilt",
	}
	for _, s := range plan.skipped {
		w, ok := want[s.series]
		if !ok || !strings.Contains(s.reason, w) {
			t.Errorf("%s: %q", s.series, s.reason)
		}
		delete(want, s.series)
	}
	for series := range want {
		t.Errorf("%s: no reason given", series)
	}
}

func TestNiftiPlanNamesAThreePlaneScoutByOrientation(t *testing.T) {
	var files []niftiFile
	inst := 0
	for _, o := range []struct{ r, c vec3 }{
		{vec3{1, 0, 0}, vec3{0, 1, 0}},  // axial
		{vec3{1, 0, 0}, vec3{0, 0, -1}}, // coronal
		{vec3{0, 1, 0}, vec3{0, 0, -1}}, // sagittal
	} {
		for i := 0; i < 3; i++ {
			inst++
			o := o
			files = append(files, headerFile("1", inst, 0, func(f *niftiFile) {
				f.seriesDesc = "Scout"
				f.r, f.c = o.r, o.c
				n := o.r.cross(o.c)
				f.ipp = n.scale(float64(i) * 5)
			}))
		}
	}
	plan := planNifti(files)
	var names []string
	for _, v := range plan.volumes {
		names = append(names, v.name)
	}
	if strings.Join(names, " ") != "1_Scout_ax 1_Scout_cor 1_Scout_sag" {
		t.Errorf("names %v, skipped %+v", names, plan.skipped)
	}
}

func TestNiftiPlanKeepsOneCopyOfADuplicatedInstance(t *testing.T) {
	var files []niftiFile
	for i := 1; i <= 4; i++ {
		files = append(files, headerFile("3", i, float64(i)*2, nil))
	}
	dup := files[1]
	dup.path += "-copy"
	files = append(files, dup)
	plan := planNifti(files)
	if len(plan.volumes) != 1 || len(plan.volumes[0].slices) != 4 {
		t.Fatalf("plan %+v skipped %+v", plan.volumes, plan.skipped)
	}
}

func TestNiftiDatatypeChoice(t *testing.T) {
	cases := []struct {
		bitsAlloc, bitsStored, pixelRep int
		want                            niftiDatatype
	}{
		{16, 12, 0, niftiInt16},  // CT
		{16, 16, 0, niftiUint16}, // PET, photon-counting CT (user decision: keep uint16)
		{16, 16, 1, niftiInt16},
		{16, 12, 1, niftiInt16},
		{8, 8, 0, niftiUint8},
		{8, 8, 1, niftiInt8},
	}
	for _, c := range cases {
		f := headerFile("1", 1, 0, func(f *niftiFile) {
			f.bitsAlloc, f.bitsStored, f.highBit, f.pixelRep = c.bitsAlloc, c.bitsStored, c.bitsStored-1, c.pixelRep
		})
		ref := sliceRefFor(&f, 0, f.ipp, vec3{0, 0, 1})
		if got, _, _, _ := niftiDatatypeFor(&f, []niftiSliceRef{ref, ref}); got != c.want {
			t.Errorf("%d in %d, rep %d: %s, want %s", c.bitsStored, c.bitsAlloc, c.pixelRep, got.name, c.want.name)
		}
	}
}

func TestNiftiBaseName(t *testing.T) {
	cases := map[[2]string]string{
		{"4", "Arterial  3.0  Br40  3"}:         "4_Arterial_3.0_Br40_3",
		{"1000", "BRAIN SPECT_CT [IRAC - AC ]"}: "1000_BRAIN_SPECT_CT_IRAC_-_AC",
		{"", ""}:                                "series",
		{"", "CON"}:                             "_CON",
		{"", ".."}:                              "series",
		{"1000", "Brain 5.0 H08s [µ-map - Recon]"}: "1000_Brain_5.0_H08s_-map_-_Recon",
		{"7", "Täst Ünïcode"}:                      "7_T_st_n_code",
	}
	for in, want := range cases {
		if got := niftiBaseName(in[0], in[1]); got != want {
			t.Errorf("niftiBaseName(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
	vols := []*niftiVolume{{name: "a"}, {name: "A"}, {name: "a"}}
	uniqueNiftiNames(vols)
	if vols[0].name != "a" || vols[1].name != "A_2" || vols[2].name != "a_3" {
		t.Errorf("unique names %q %q %q", vols[0].name, vols[1].name, vols[2].name)
	}
}
