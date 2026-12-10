package main

// Volume geometry for the NIfTI converter: patient-space vectors, the affine a
// stack of DICOM slices implies, and the two voxel layouts dcm2niix writes,
// reproduced so a file from here and one from dcm2niix line up voxel for voxel
// (user decision 2026-12-10: match dcm2niix).
//
// DICOM states positions in LPS (x towards the patient's left, y posterior,
// z superior); NIfTI's scanner space is RAS, so x and y change sign. Image
// Orientation (Patient) gives r, the direction along a row (increasing column
// index), and c, the direction down a column (increasing row index). Pixel
// Spacing is (row spacing, column spacing): the first value is the distance
// between rows, so it pairs with c, and the second pairs with r. Getting that
// pairing backwards is invisible on square pixels and wrong on every other.
//
// The layouts, as dcm2niix's console/nii_dicom_batch.cpp applies them after
// sorting slices so k ascends along n = r × c:
//   - by default the rows are reversed (nii_flipY): NIfTI voxel (i, j, k) is
//     row R-1-j, column i of slice k;
//   - for an MR 3D acquisition that is not EPI, with every slice gap within 10 %
//     of the first, nii_setOrtho instead re-orders the axes to lie closest to
//     RAS, each running from the volume's most left-posterior-inferior corner;
//   - the same MR 3D acquisition with uneven gaps keeps DICOM's own order, no
//     flip at all.
// All three are a volumeLayout: which source axis each output axis reads, and
// whether it reads it backwards.

import "math"

type vec3 [3]float64

func (a vec3) add(b vec3) vec3      { return vec3{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }
func (a vec3) sub(b vec3) vec3      { return vec3{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func (a vec3) scale(s float64) vec3 { return vec3{a[0] * s, a[1] * s, a[2] * s} }
func (a vec3) dot(b vec3) float64   { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func (a vec3) norm() float64        { return math.Sqrt(a.dot(a)) }

func (a vec3) cross(b vec3) vec3 {
	return vec3{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

// unit is a scaled to length 1; ok=false for a vector too short to have a
// direction.
func (a vec3) unit() (vec3, bool) {
	n := a.norm()
	if n < 1e-6 {
		return vec3{}, false
	}
	return a.scale(1 / n), true
}

// affine is a NIfTI voxel-to-world transform in RAS millimetres: rows x, y, z;
// columns i, j, k, then the translation.
type affine [3][4]float64

func (m affine) col(j int) vec3 { return vec3{m[0][j], m[1][j], m[2][j]} }

func (m *affine) setCol(j int, v vec3) {
	m[0][j], m[1][j], m[2][j] = v[0], v[1], v[2]
}

// apply maps a voxel coordinate to world space.
func (m affine) apply(v vec3) vec3 {
	var out vec3
	for i := 0; i < 3; i++ {
		out[i] = m[i][0]*v[0] + m[i][1]*v[1] + m[i][2]*v[2] + m[i][3]
	}
	return out
}

// lpsToRAS changes the sign of x and y.
func lpsToRAS(v vec3) vec3 { return vec3{-v[0], -v[1], v[2]} }

// rawStackAffine is the affine of a stack in DICOM's own voxel order: i along
// r (column index), j along c (row index), k along n̂ in steps of dSlice from
// origin, the first slice's Image Position (Patient). Inputs in LPS; the result
// is RAS.
func rawStackAffine(r, c, nHat vec3, dCol, dRow, dSlice float64, origin vec3) affine {
	var m affine
	m.setCol(0, lpsToRAS(r.scale(dCol)))
	m.setCol(1, lpsToRAS(c.scale(dRow)))
	m.setCol(2, lpsToRAS(nHat.scale(dSlice)))
	m.setCol(3, lpsToRAS(origin))
	return m
}

// volumeLayout says, for each output axis, which source axis it reads (0 =
// column, 1 = row, 2 = slice) and whether it reads it from the far end.
type volumeLayout struct {
	src  [3]int
	flip [3]bool
}

var (
	// rawLayout keeps DICOM's order: dcm2niix's MR 3D case with uneven gaps.
	rawLayout = volumeLayout{src: [3]int{0, 1, 2}}
	// flipYLayout reverses the rows: dcm2niix's default (nii_flipY).
	flipYLayout = volumeLayout{src: [3]int{0, 1, 2}, flip: [3]bool{false, true, false}}
)

// keepsSlices reports whether output slice z is a whole source slice (possibly
// reordered within the plane). When it is, a volume can be written one slice
// at a time; when not, the whole volume has to be in memory first.
func (l volumeLayout) keepsSlices() bool { return l.src[2] == 2 }

// apply gives the output dimensions, voxel sizes and affine for a source
// volume of dims (columns, rows, slices) with voxel sizes pix and affine raw.
// Output axis j is source axis src[j], reversed when flip[j]; the origin moves
// to the source voxel that becomes output (0, 0, 0).
func (l volumeLayout) apply(raw affine, dims [3]int, pix [3]float64) (outDims [3]int, outPix [3]float64, out affine) {
	var corner vec3
	for j := 0; j < 3; j++ {
		s := l.src[j]
		outDims[j] = dims[s]
		outPix[j] = pix[s]
		v := raw.col(s)
		if l.flip[j] {
			v = v.scale(-1)
			corner[s] = float64(dims[s] - 1)
		}
		out.setCol(j, v)
	}
	out.setCol(3, raw.apply(corner))
	return outDims, outPix, out
}

// sourceIndex maps an output voxel to the source voxel it reads.
func (l volumeLayout) sourceIndex(out [3]int, dims [3]int) (src [3]int) {
	for j := 0; j < 3; j++ {
		s := l.src[j]
		if l.flip[j] {
			src[s] = dims[s] - 1 - out[j]
		} else {
			src[s] = out[j]
		}
	}
	return src
}

// orthoLayout is dcm2niix's nii_setOrtho (console/nii_ortho.cpp), ported
// decision for decision: find the corner of the volume nearest its minimum
// world coordinate, flip whichever axes run away from it, then pick the axis
// permutation whose columns best match x, y and z. It decides only; apply
// carries it out. The arithmetic is float32, as there, since a tie or a near
// tie between two permutations must break the same way it does in dcm2niix.
func orthoLayout(raw affine, dims [3]int) volumeLayout {
	var s [3][4]float32
	for i := 0; i < 3; i++ {
		for j := 0; j < 4; j++ {
			s[i][j] = float32(raw[i][j])
		}
	}
	if isCanonical33(s) {
		return rawLayout
	}
	flipVec := minCornerFlip(s, dims)
	orient := bestOrient(s, flipVec)
	// setOrientVec: orient[i][j] != 0 means output axis j reads source axis i,
	// reversed when negative.
	var l volumeLayout
	identity := true
	for j := 0; j < 3; j++ {
		for i := 0; i < 3; i++ {
			if orient[i][j] != 0 {
				l.src[j] = i
				l.flip[j] = orient[i][j] < 0
			}
		}
		if l.src[j] != j || l.flip[j] {
			identity = false
		}
	}
	if identity {
		return rawLayout
	}
	return l
}

// isCanonical33 is isMat44Canonical: positive diagonal, zero elsewhere.
func isCanonical33(s [3][4]float32) bool {
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			if i == j && s[i][j] <= 0 {
				return false
			}
			if i != j && s[i][j] != 0 {
				return false
			}
		}
	}
	return true
}

// minCornerFlip returns, per source axis, -1 if the axis must be read
// backwards so that voxel 0 sits at the corner closest to the volume's
// minimum world coordinate, else 1.
func minCornerFlip(s [3][4]float32, dims [3]int) [3]int {
	var corners [8][3]float32
	var flips [8][3]int
	for c := 0; c < 8; c++ {
		var v [3]float32
		for a := 0; a < 3; a++ {
			flips[c][a] = 1
			if c&(1<<a) != 0 {
				flips[c][a] = -1
				v[a] = float32(dims[a] - 1)
			}
		}
		for i := 0; i < 3; i++ {
			corners[c][i] = s[i][0]*v[0] + s[i][1]*v[1] + s[i][2]*v[2] + s[i][3]
		}
	}
	lo := corners[0]
	for c := 1; c < 8; c++ {
		for i := 0; i < 3; i++ {
			lo[i] = min(lo[i], corners[c][i])
		}
	}
	dist := func(p [3]float32) float32 {
		dx, dy, dz := float64(p[0]-lo[0]), float64(p[1]-lo[1]), float64(p[2]-lo[2])
		return float32(math.Sqrt(dx*dx + dy*dy + dz*dz))
	}
	best, bestD := 0, dist(corners[0])
	for c := 1; c < 8; c++ {
		if d := dist(corners[c]); d < bestD {
			best, bestD = c, d
		}
	}
	return flips[best]
}

// bestOrient is getBestOrient: of the six axis permutations, carrying
// flipVec's signs, the one whose dot-product residual with the affine's 3×3 is
// largest. Rows of the result are source axes, columns output axes.
func bestOrient(s [3][4]float32, flipVec [3]int) [3][3]float32 {
	f := [3]float32{float32(flipVec[0]), float32(flipVec[1]), float32(flipVec[2])}
	// Row-major, exactly as LOAD_MAT33 lists them in nii_ortho.cpp.
	candidates := [6][3][3]float32{
		{{f[0], 0, 0}, {0, f[1], 0}, {0, 0, f[2]}},
		{{f[0], 0, 0}, {0, 0, f[1]}, {0, f[2], 0}},
		{{0, f[0], 0}, {f[1], 0, 0}, {0, 0, f[2]}},
		{{0, f[0], 0}, {0, 0, f[1]}, {f[2], 0, 0}},
		{{0, 0, f[0]}, {f[1], 0, 0}, {0, f[2], 0}},
		{{0, 0, f[0]}, {0, f[1], 0}, {f[2], 0, 0}},
	}
	// dcm2niix leaves its result uninitialised when no candidate scores above
	// zero, which a real affine never produces; the unpermuted candidate is
	// the defined stand-in.
	ret := candidates[0]
	var bestScore float32
	for _, m := range candidates {
		// getOrthoResidual: sum of orig[i][j] * m[j][i] (Matlab a'.*b).
		var score float32
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				score += s[i][j] * m[j][i]
			}
		}
		if score > bestScore {
			bestScore, ret = score, m
		}
	}
	return ret
}

// niftiQuatern is the qform of an affine: quaternion (b, c, d), offset and
// qfac, as nifti1_io.c's nifti_mat44_to_quatern computes them.
type niftiQuatern struct {
	b, c, d    float64
	qx, qy, qz float64
	qfac       float64
}

// quaternFromAffine ports nifti_mat44_to_quatern, including its polar
// decomposition, so a matrix whose columns are not quite orthogonal (Image
// Orientation (Patient) is decimal text, rounded) gets the nearest rotation
// rather than a malformed quaternion.
func quaternFromAffine(m affine) niftiQuatern {
	q := niftiQuatern{qx: m[0][3], qy: m[1][3], qz: m[2][3]}
	r11, r12, r13 := m[0][0], m[0][1], m[0][2]
	r21, r22, r23 := m[1][0], m[1][1], m[1][2]
	r31, r32, r33 := m[2][0], m[2][1], m[2][2]

	xd := math.Sqrt(r11*r11 + r21*r21 + r31*r31)
	yd := math.Sqrt(r12*r12 + r22*r22 + r32*r32)
	zd := math.Sqrt(r13*r13 + r23*r23 + r33*r33)
	if xd == 0 {
		r11, r21, r31, xd = 1, 0, 0, 1
	}
	if yd == 0 {
		r22, r12, r32, yd = 1, 0, 0, 1
	}
	if zd == 0 {
		r33, r13, r23, zd = 1, 0, 0, 1
	}
	r11, r21, r31 = r11/xd, r21/xd, r31/xd
	r12, r22, r32 = r12/yd, r22/yd, r32/yd
	r13, r23, r33 = r13/zd, r23/zd, r33/zd

	p := polar33([3][3]float64{{r11, r12, r13}, {r21, r22, r23}, {r31, r32, r33}})
	r11, r12, r13 = p[0][0], p[0][1], p[0][2]
	r21, r22, r23 = p[1][0], p[1][1], p[1][2]
	r31, r32, r33 = p[2][0], p[2][1], p[2][2]

	det := r11*r22*r33 - r11*r32*r23 - r21*r12*r33 + r21*r32*r13 + r31*r12*r23 - r31*r22*r13
	if det > 0 {
		q.qfac = 1
	} else {
		q.qfac = -1
		r13, r23, r33 = -r13, -r23, -r33
	}

	a := r11 + r22 + r33 + 1
	var b, c, d float64
	if a > 0.5 {
		a = 0.5 * math.Sqrt(a)
		b = 0.25 * (r32 - r23) / a
		c = 0.25 * (r13 - r31) / a
		d = 0.25 * (r21 - r12) / a
	} else {
		xd = 1 + r11 - (r22 + r33)
		yd = 1 + r22 - (r11 + r33)
		zd = 1 + r33 - (r11 + r22)
		switch {
		case xd > 1:
			b = 0.5 * math.Sqrt(xd)
			c = 0.25 * (r12 + r21) / b
			d = 0.25 * (r13 + r31) / b
			a = 0.25 * (r32 - r23) / b
		case yd > 1:
			c = 0.5 * math.Sqrt(yd)
			b = 0.25 * (r12 + r21) / c
			d = 0.25 * (r23 + r32) / c
			a = 0.25 * (r13 - r31) / c
		default:
			d = 0.5 * math.Sqrt(zd)
			b = 0.25 * (r13 + r31) / d
			c = 0.25 * (r23 + r32) / d
			a = 0.25 * (r21 - r12) / d
		}
		if a < 0 {
			b, c, d = -b, -c, -d
		}
	}
	q.b, q.c, q.d = b, c, d
	return q
}

// polar33 is nifti_mat33_polar: the orthogonal matrix nearest a, by the
// scaled Newton iteration Z = (γX + γ⁻¹X⁻ᵀ)/2.
func polar33(a [3][3]float64) [3][3]float64 {
	x := a
	gam := det33(x)
	for gam == 0 {
		gam = 0.00001 * (0.001 + rowNorm33(x))
		x[0][0] += gam
		x[1][1] += gam
		x[2][2] += gam
		gam = det33(x)
	}
	dif := 1.0
	var z [3][3]float64
	for k := 1; ; k++ {
		y := inverse33(x)
		gmi := 1.0
		gam = 1.0
		if dif > 0.3 {
			alp := math.Sqrt(rowNorm33(x) * colNorm33(x))
			bet := math.Sqrt(rowNorm33(y) * colNorm33(y))
			gam = math.Sqrt(bet / alp)
			gmi = 1 / gam
		}
		dif = 0
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				z[i][j] = 0.5 * (gam*x[i][j] + gmi*y[j][i])
				dif += math.Abs(z[i][j] - x[i][j])
			}
		}
		if k > 100 || dif < 3e-6 {
			return z
		}
		x = z
	}
}

func det33(m [3][3]float64) float64 {
	return m[0][0]*(m[1][1]*m[2][2]-m[1][2]*m[2][1]) -
		m[0][1]*(m[1][0]*m[2][2]-m[1][2]*m[2][0]) +
		m[0][2]*(m[1][0]*m[2][1]-m[1][1]*m[2][0])
}

func inverse33(m [3][3]float64) [3][3]float64 {
	d := det33(m)
	if d == 0 {
		return [3][3]float64{}
	}
	inv := 1 / d
	return [3][3]float64{
		{(m[1][1]*m[2][2] - m[1][2]*m[2][1]) * inv, (m[0][2]*m[2][1] - m[0][1]*m[2][2]) * inv, (m[0][1]*m[1][2] - m[0][2]*m[1][1]) * inv},
		{(m[1][2]*m[2][0] - m[1][0]*m[2][2]) * inv, (m[0][0]*m[2][2] - m[0][2]*m[2][0]) * inv, (m[0][2]*m[1][0] - m[0][0]*m[1][2]) * inv},
		{(m[1][0]*m[2][1] - m[1][1]*m[2][0]) * inv, (m[0][1]*m[2][0] - m[0][0]*m[2][1]) * inv, (m[0][0]*m[1][1] - m[0][1]*m[1][0]) * inv},
	}
}

// rowNorm33 is the largest row sum of absolute values.
func rowNorm33(m [3][3]float64) float64 {
	best := 0.0
	for i := 0; i < 3; i++ {
		best = max(best, math.Abs(m[i][0])+math.Abs(m[i][1])+math.Abs(m[i][2]))
	}
	return best
}

// colNorm33 is the largest column sum of absolute values.
func colNorm33(m [3][3]float64) float64 {
	best := 0.0
	for j := 0; j < 3; j++ {
		best = max(best, math.Abs(m[0][j])+math.Abs(m[1][j])+math.Abs(m[2][j]))
	}
	return best
}
