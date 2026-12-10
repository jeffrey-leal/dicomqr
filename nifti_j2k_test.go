//go:build openjpeg

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	sdicom "github.com/suyashkumar/dicom"
	"github.com/suyashkumar/dicom/pkg/tag"
)

// The NM reconstruction fixture is JPEG 2000, as the sample SPECT is, so
// this test needs the openjpeg tag: its helpers live in modify_j2k_test.go.

func TestNiftiNMReconWithNegativeSpacing(t *testing.T) {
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
