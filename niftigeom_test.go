package main

import (
	"math"
	"testing"
)

// The golden values are dcm2niix v1.0.20261029's output for three sample
// series (user decision 2026-12-10: match dcm2niix), with the DICOM geometry
// they came from: the default row flip on an axial CT and on an oblique 2-D
// coronal MR, and nii_setOrtho on a 3-D VIBE. Positions agree to a few
// hundredths of a millimetre, not exactly — dcm2niix takes the slice step from
// the first two (decimal-rounded) positions and, on Siemens MR, more precise
// orientation from the private CSA header, where this uses the mean step and
// the standard Image Orientation (Patient).

func closeTo(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func checkAffine(t *testing.T, got affine, want [3][4]float64, dirTol, posTol float64) {
	t.Helper()
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			if !closeTo(got[i][j], want[i][j], dirTol) {
				t.Errorf("affine[%d][%d] = %.6f, want %.6f", i, j, got[i][j], want[i][j])
			}
		}
		if !closeTo(got[i][3], want[i][3], posTol) {
			t.Errorf("affine[%d][3] = %.5f, want %.5f", i, got[i][3], want[i][3])
		}
	}
}

func TestFlipYLayoutMatchesDcm2niixAxialCT(t *testing.T) {
	// GORDON "Arterial 3.0 Br40 3 (4)": 234 axial slices, 512², 0.7734375 mm.
	r, c := vec3{1, 0, 0}, vec3{0, 1, 0}
	nHat := r.cross(c)
	p0 := vec3{-195.61328125, -351.11328125, -1166.4}
	raw := rawStackAffine(r, c, nHat, 0.7734375, 0.7734375, 3, p0)
	dims, pix, aff := flipYLayout.apply(raw, [3]int{512, 512, 234}, [3]float64{0.7734375, 0.7734375, 3})
	if dims != [3]int{512, 512, 234} || pix != [3]float64{0.7734375, 0.7734375, 3} {
		t.Fatalf("dims %v pix %v", dims, pix)
	}
	checkAffine(t, aff, [3][4]float64{
		{-0.7734375, 0, 0, 195.61328125},
		{0, 0.7734375, 0, -44.11328125},
		{0, 0, 3, -1166.4},
	}, 1e-9, 1e-6)
	q := quaternFromAffine(aff)
	if q.qfac != -1 || !closeTo(q.b, 0, 1e-9) || !closeTo(q.c, 1, 1e-9) || !closeTo(q.d, 0, 1e-9) {
		t.Errorf("quatern %+v, want b=0 c=1 d=0 qfac=-1", q)
	}
}

func TestFlipYLayoutMatchesDcm2niixObliqueCoronal(t *testing.T) {
	// FLOWERS "T2ss Coro MBH (3)": 35 coronal 2-D slices, 704 × 840, 7.2 mm apart.
	r, c := vec3{0.999351, 0, 0.0360162}, vec3{0.0360162, 0, -0.999351}
	r, _ = r.unit()
	c, _ = c.unit()
	nHat, _ := r.cross(c).unit()
	first, last := vec3{-176.604, -129.981, 211.572}, vec3{-176.604, 114.819, 211.572}
	dSlice := (last.dot(nHat) - first.dot(nHat)) / 34
	raw := rawStackAffine(r, c, nHat, 0.5327, 0.5327, dSlice, first)
	_, _, aff := flipYLayout.apply(raw, [3]int{704, 840, 35}, [3]float64{0.5327, 0.5327, dSlice})
	checkAffine(t, aff, [3][4]float64{
		{-0.5324, 0.0192, 0, 160.5071},
		{0, 0, -7.2, 129.981},
		{0.0192, 0.5324, 0, -235.0734},
	}, 1e-3, 0.01)
	q := quaternFromAffine(aff)
	if q.qfac != -1 || !closeTo(q.b, -0.012736, 1e-4) || !closeTo(q.c, -0.706992, 1e-4) || !closeTo(q.d, -0.706992, 1e-4) {
		t.Errorf("quatern %+v", q)
	}
}

func TestOrthoLayoutMatchesDcm2niixVIBE(t *testing.T) {
	// FLOWERS "In Out Phase BH (5)", echo 1: a 3-D VIBE, 100 axial-oblique
	// slices of 320 × 270, which dcm2niix re-orients rather than row-flips.
	r, c := vec3{0.996067, 0, 0.088605}, vec3{0, 1, 0}
	r, _ = r.unit()
	nHat, _ := r.cross(c).unit()
	first, last := vec3{-159.91, -169.459, -140.092}, vec3{-186.226, -169.459, 155.74}
	dSlice := (last.dot(nHat) - first.dot(nHat)) / 99
	srcDims := [3]int{320, 270, 100}
	raw := rawStackAffine(r, c, nHat, 1.1875, 1.1875, dSlice, first)
	l := orthoLayout(raw, srcDims)
	want := volumeLayout{src: [3]int{0, 1, 2}, flip: [3]bool{true, true, false}}
	if l != want {
		t.Fatalf("layout %+v, want %+v (px[::-1, ::-1])", l, want)
	}
	dims, _, aff := l.apply(raw, srcDims, [3]float64{1.1875, 1.1875, dSlice})
	if dims != srcDims {
		t.Errorf("dims %v", dims)
	}
	checkAffine(t, aff, [3][4]float64{
		{1.1828293800354004, 0, 0.26579922437667847, -217.4106903076172},
		{0, 1.1875, 0, -149.97850036621094},
		{-0.10521842539310455, 0, 2.988023519515991, -106.5096435546875},
	}, 1e-3, 0.05)
	q := quaternFromAffine(aff)
	if q.qfac != 1 || !closeTo(q.b, 0, 1e-6) || !closeTo(q.c, 0.044346, 1e-4) || !closeTo(q.d, 0, 1e-6) {
		t.Errorf("quatern %+v", q)
	}
}

func TestOrthoLayoutPermutesASagittalAcquisition(t *testing.T) {
	// A sagittal 3-D acquisition: rows run anterior→posterior, columns
	// superior→inferior. Re-oriented, output x must come from the slice axis.
	r, c := vec3{0, 1, 0}, vec3{0, 0, -1}
	nHat := r.cross(c) // (-1, 0, 0): slices step towards the right
	srcDims := [3]int{192, 256, 176}
	raw := rawStackAffine(r, c, nHat, 1, 1, 1, vec3{90, -120, 130})
	l := orthoLayout(raw, srcDims)
	if l.keepsSlices() {
		t.Fatalf("layout %+v keeps the slice axis; a sagittal stack must move it to x", l)
	}
	dims, _, aff := l.apply(raw, srcDims, [3]float64{1, 1, 1})
	if dims != [3]int{176, 192, 256} {
		t.Errorf("dims %v, want slices × columns × rows", dims)
	}
	// Every output axis runs towards +R, +A, +S.
	for j := 0; j < 3; j++ {
		col := aff.col(j)
		if col[j] <= 0 {
			t.Errorf("axis %d = %v, want positive along world axis %d", j, col, j)
		}
	}
}

func TestOrthoLayoutLeavesACanonicalVolume(t *testing.T) {
	var raw affine
	raw.setCol(0, vec3{1, 0, 0})
	raw.setCol(1, vec3{0, 1, 0})
	raw.setCol(2, vec3{0, 0, 2})
	if l := orthoLayout(raw, [3]int{4, 4, 4}); l != rawLayout {
		t.Errorf("canonical affine re-oriented: %+v", l)
	}
}

// quaternToAffine is nifti_quatern_to_mat44, the reader's half of the qform.
func quaternToAffine(q niftiQuatern, dx, dy, dz float64) [3][3]float64 {
	b, c, d := q.b, q.c, q.d
	a := 1 - (b*b + c*c + d*d)
	if a < 1e-7 {
		s := 1 / math.Sqrt(b*b+c*c+d*d)
		b, c, d, a = b*s, c*s, d*s, 0
	} else {
		a = math.Sqrt(a)
	}
	if q.qfac < 0 {
		dz = -dz
	}
	return [3][3]float64{
		{(a*a + b*b - c*c - d*d) * dx, 2 * (b*c - a*d) * dy, 2 * (b*d + a*c) * dz},
		{2 * (b*c + a*d) * dx, (a*a + c*c - b*b - d*d) * dy, 2 * (c*d - a*b) * dz},
		{2 * (b*d - a*c) * dx, 2 * (c*d + a*b) * dy, (a*a + d*d - c*c - b*b) * dz},
	}
}

func TestQuaternionRoundTrips(t *testing.T) {
	// Every layout of an oblique stack: the qform a reader rebuilds must be
	// the sform written, proper rotation or not.
	r, _ := vec3{0.8, 0.6, 0}.unit()
	c, _ := vec3{-0.36, 0.48, -0.8}.unit()
	nHat, _ := r.cross(c).unit()
	raw := rawStackAffine(r, c, nHat, 0.7, 0.9, 2.5, vec3{10, 20, 30})
	srcDims := [3]int{64, 48, 20}
	layouts := []volumeLayout{rawLayout, flipYLayout, orthoLayout(raw, srcDims),
		{src: [3]int{2, 0, 1}, flip: [3]bool{true, false, true}}}
	for _, l := range layouts {
		_, pix, aff := l.apply(raw, srcDims, [3]float64{0.7, 0.9, 2.5})
		q := quaternFromAffine(aff)
		m := quaternToAffine(q, pix[0], pix[1], pix[2])
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				if !closeTo(m[i][j], aff[i][j], 1e-6) {
					t.Errorf("layout %+v: qform[%d][%d] = %.7f, sform %.7f", l, i, j, m[i][j], aff[i][j])
				}
			}
		}
	}
}

func TestLayoutIndexingAgreesWithAffine(t *testing.T) {
	// The voxel a layout reads must be the voxel its affine places: for every
	// output corner, the source voxel's raw position equals the output
	// position.
	r, _ := vec3{0.8, 0.6, 0}.unit()
	c, _ := vec3{-0.36, 0.48, -0.8}.unit()
	nHat, _ := r.cross(c).unit()
	raw := rawStackAffine(r, c, nHat, 0.7, 0.9, 2.5, vec3{10, 20, 30})
	srcDims := [3]int{5, 4, 3}
	for _, l := range []volumeLayout{flipYLayout, {src: [3]int{2, 0, 1}, flip: [3]bool{true, false, true}},
		{src: [3]int{1, 2, 0}, flip: [3]bool{false, true, false}}} {
		dims, _, aff := l.apply(raw, srcDims, [3]float64{})
		for _, o := range [][3]int{{0, 0, 0}, {dims[0] - 1, 0, 0}, {0, dims[1] - 1, dims[2] - 1}, {dims[0] - 1, dims[1] - 1, dims[2] - 1}} {
			s := l.sourceIndex(o, srcDims)
			got := aff.apply(vec3{float64(o[0]), float64(o[1]), float64(o[2])})
			want := raw.apply(vec3{float64(s[0]), float64(s[1]), float64(s[2])})
			if got.sub(want).norm() > 1e-9 {
				t.Errorf("layout %+v voxel %v: affine puts it at %v, source voxel %v is at %v", l, o, got, s, want)
			}
		}
	}
}

func TestRemapPlaneMatchesWriteReoriented(t *testing.T) {
	cols, rows, bpv := 5, 3, 2
	raw := make([]byte, cols*rows*bpv)
	for i := range raw {
		raw[i] = byte(i)
	}
	for _, l := range []volumeLayout{rawLayout, flipYLayout,
		{src: [3]int{1, 0, 2}, flip: [3]bool{true, false, false}},
		{src: [3]int{1, 0, 2}, flip: [3]bool{false, true, true}}} {
		var buf byteSink
		if err := writeReoriented(&buf, raw, [3]int{cols, rows, 1}, l, bpv); err != nil {
			t.Fatal(err)
		}
		if got := remapPlane(raw, cols, rows, bpv, l); string(got) != string(buf) {
			t.Errorf("layout %+v: remapPlane %v, writeReoriented %v", l, got, []byte(buf))
		}
	}
}

type byteSink []byte

func (b *byteSink) Write(p []byte) (int, error) {
	*b = append(*b, p...)
	return len(p), nil
}

func TestStoredBits(t *testing.T) {
	cases := []struct {
		name      string
		bits      storedBits
		raw       uint32
		want      int32
		wantWidth int
	}{
		{"overlay bit above a 12-bit value", storedBitsOf(16, 12, 11, 0), 0x1000 | 100, 100, 12},
		{"signed 12-bit without sign extension", storedBitsOf(16, 12, 11, 1), uint32(-100 & 0xFFF), -100, 12},
		{"signed 12-bit already sign-extended", storedBitsOf(16, 12, 11, 1), 0xFF9C, -100, 12},
		{"value stored high in the cell", storedBitsOf(16, 12, 15, 0), 100 << 4, 100, 12},
		{"header outside the cell means all of it", storedBitsOf(16, 0, 11, 0), 0xFFFF, 0xFFFF, 16},
		{"full 16-bit signed", storedBitsOf(16, 16, 15, 1), 0xFFFF, -1, 16},
		{"full 16-bit unsigned", storedBitsOf(16, 16, 15, 0), 0xFFFF, 0xFFFF, 16},
		{"signed 8-bit", storedBitsOf(8, 8, 7, 1), 0xFE, -2, 8},
		{"decoded 12-bit keeps the codestream's overlay out", storedBitsOfDecoded(16, 12, 11, 0), 0x1000 | 7, 7, 12},
		{"decoded field starting high is left as given", storedBitsOfDecoded(16, 12, 15, 0), 0x1234, 0x1234, 16},
		{"decoded signed whole cell", storedBitsOfDecoded(16, 16, 15, 1), 0x8000, -32768, 16},
	}
	for _, c := range cases {
		if got := c.bits.value(c.raw); got != c.want {
			t.Errorf("%s: value(%#x) = %d, want %d", c.name, c.raw, got, c.want)
		}
		if c.bits.width != c.wantWidth {
			t.Errorf("%s: width %d, want %d", c.name, c.bits.width, c.wantWidth)
		}
	}
}
