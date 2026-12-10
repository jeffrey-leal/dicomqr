package main

// Writing a planned NIfTI volume (niftiplan.go): one NIfTI-1 single file
// (.nii, or .nii.gz), header and voxels, written to a temporary name and
// renamed into place only once complete, so a failed or cancelled volume
// leaves nothing behind that a script could mistake for a finished one.
//
// Slices are read and decoded on a small pool and written strictly in order:
// workers claim slices in output order, at most a window ahead of the writer,
// so memory holds a bounded number of slices however large the volume. A
// layout that keeps each output slice a whole source slice (dcm2niix's default,
// and most MR 3D volumes) streams this way. One that moves the slice axis into
// the plane (an MR 3D acquisition re-oriented by nii_setOrtho) needs every
// slice before the first output row exists, so that volume is assembled in
// memory first — one volume at a time, the only full-volume buffer a run holds.
//
// The pool is a good neighbour, as the modification engine's is: half the
// logical processors between 2 and 8 (DICOMQR_NIFTI_WORKERS overrides), at
// below-normal priority. A .nii.gz is deflated in parallel too (niftigzip.go),
// and the decoding and the compressing draw on one set of that many CPU
// tokens, so together they never use more cores than the allowance.

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	sdicom "github.com/suyashkumar/dicom"
	"github.com/suyashkumar/dicom/pkg/frame"
	"github.com/suyashkumar/dicom/pkg/tag"
)

// niftiVoxOffset is where voxel data starts: the 348-byte header and the four
// extension bytes, all zero (no extensions).
const niftiVoxOffset = 352

// niftiHeader encodes a volume's NIfTI-1 header and extension flag. The
// fields dcm2niix fills are filled the same way: dims, datatype, pixdim with
// qfac in pixdim[0], scaling, xyzt_units = mm + s, qform and sform both
// scanner-based (code 1), 'r' in regular. descrip names this program rather
// than carrying dcm2niix's acquisition time, a study detail that has no place
// in a file that may travel. For MR, pixdim[4] is the repetition time in
// seconds, as dcm2niix writes it; for another 4-D file, the interval between
// time frames, 0 when it varies, as dcm2niix writes that too.
func niftiHeader(v *niftiVolume) []byte {
	b := make([]byte, niftiVoxOffset)
	le := binary.LittleEndian
	putF32 := func(off int, f float64) { le.PutUint32(b[off:], math.Float32bits(float32(f))) }

	le.PutUint32(b[0:], 348)
	b[38] = 'r'
	dims := [8]int{3, v.dims[0], v.dims[1], v.dims[2], 1, 1, 1, 1}
	if v.volumes() > 1 {
		dims[0], dims[4] = 4, v.volumes()
	}
	for i, d := range dims {
		le.PutUint16(b[40+2*i:], uint16(d))
	}
	le.PutUint16(b[70:], uint16(v.dtype.code))
	le.PutUint16(b[72:], uint16(v.dtype.bitpix))

	q := quaternFromAffine(v.aff)
	pix := [8]float64{q.qfac, v.pixdim[0], v.pixdim[1], v.pixdim[2]}
	switch {
	case v.modality == "MR":
		pix[4] = v.trSec
	case v.volumes() > 1:
		pix[4] = v.tStepSec
	}
	for i, p := range pix {
		putF32(76+4*i, p)
	}
	putF32(108, niftiVoxOffset)
	putF32(112, v.sclSlope)
	putF32(116, v.sclInter)
	b[123] = 10 // NIFTI_UNITS_MM | NIFTI_UNITS_SEC
	copy(b[148:228], "dicomqr "+version)
	le.PutUint16(b[252:], 1) // qform_code: scanner
	le.PutUint16(b[254:], 1) // sform_code: scanner
	for i, f := range []float64{q.b, q.c, q.d, q.qx, q.qy, q.qz} {
		putF32(256+4*i, f)
	}
	for row := 0; row < 3; row++ {
		for col := 0; col < 4; col++ {
			putF32(280+16*row+4*col, v.aff[row][col])
		}
	}
	copy(b[344:], "n+1\x00")
	return b
}

// niftiWorkerCount is how many slices a run decodes at once.
func niftiWorkerCount() int {
	w := max(2, min(runtime.NumCPU()/2, 8))
	if s := os.Getenv("DICOMQR_NIFTI_WORKERS"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			w = min(n, 64)
		}
	}
	return w
}

// niftiFrames gives the native frames of one file: read one at a time from
// the file where the library would read it the same way (nativeframes.go),
// otherwise parsed — and decompressed — in full.
type niftiFrames struct {
	native *nativeFrameSource
	frames []frame.INativeFrame
}

func loadNiftiFrames(path string, tokens cpuTokens) (*niftiFrames, error) {
	if _, src, ok := openNativeFrameSource(path); ok {
		return &niftiFrames{native: src}, nil
	}
	ds, err := safeParseFile(path, nil)
	if err != nil {
		return nil, err
	}
	el, err := ds.FindElementByTag(tag.PixelData)
	if err != nil {
		return nil, errors.New("no pixel data")
	}
	info, ok := el.Value.GetValue().(sdicom.PixelDataInfo)
	if !ok {
		return nil, errors.New("unreadable pixel data")
	}
	if info.IsEncapsulated {
		if info, _, err = decompressPixelData(&ds, info, datasetTransferSyntaxUID(&ds), tokens); err != nil {
			return nil, err
		}
	}
	out := &niftiFrames{frames: make([]frame.INativeFrame, len(info.Frames))}
	for i, fr := range info.Frames {
		if fr == nil || fr.IsEncapsulated() || fr.NativeData == nil {
			return nil, fmt.Errorf("frame %d: no native pixel data", i+1)
		}
		out.frames[i] = fr.NativeData
	}
	return out, nil
}

func (f *niftiFrames) frame(i int) (frame.INativeFrame, error) {
	if f.native != nil {
		if i < 0 || i >= f.native.frames {
			return nil, fmt.Errorf("frame %d of %d", i+1, f.native.frames)
		}
		fr, err := f.native.frame(i)
		if err != nil {
			return nil, err
		}
		return fr.NativeData, nil
	}
	if i < 0 || i >= len(f.frames) {
		return nil, fmt.Errorf("frame %d of %d", i+1, len(f.frames))
	}
	return f.frames[i], nil
}

// frameValues extracts the stored values of a greyscale frame.
func frameValues(nf frame.INativeFrame, bits storedBits, rows, cols int) ([]int32, error) {
	if nf.Rows() != rows || nf.Cols() != cols {
		return nil, fmt.Errorf("image is %d×%d where the series is %d×%d", nf.Cols(), nf.Rows(), cols, rows)
	}
	if nf.SamplesPerPixel() != 1 {
		return nil, errors.New("decoded to colour")
	}
	n := rows * cols
	out := make([]int32, n)
	switch raw := nf.RawDataSlice().(type) {
	case []uint8:
		if len(raw) < n {
			return nil, errors.New("pixel data too short")
		}
		for i := range out {
			out[i] = bits.value(uint32(raw[i]))
		}
	case []uint16:
		if len(raw) < n {
			return nil, errors.New("pixel data too short")
		}
		for i := range out {
			out[i] = bits.value(uint32(raw[i]))
		}
	case []uint32:
		if len(raw) < n {
			return nil, errors.New("pixel data too short")
		}
		for i := range out {
			out[i] = bits.value(raw[i])
		}
	default:
		return nil, fmt.Errorf("unexpected sample type %T", raw)
	}
	return out, nil
}

// encodeNiftiValues writes values as the volume's voxel type, little-endian.
func encodeNiftiValues(vals []int32, dt niftiDatatype, slope, inter float64, dst []byte) {
	le := binary.LittleEndian
	switch dt {
	case niftiUint8, niftiInt8:
		for i, v := range vals {
			dst[i] = byte(v)
		}
	case niftiInt16, niftiUint16:
		for i, v := range vals {
			le.PutUint16(dst[2*i:], uint16(v))
		}
	case niftiFloat32:
		for i, v := range vals {
			le.PutUint32(dst[4*i:], math.Float32bits(float32(float64(v)*slope+inter)))
		}
	}
}

// remapPlane re-orders one encoded source slice into the plane of an output
// slice, for a layout that keeps slices whole.
func remapPlane(raw []byte, cols, rows, bpv int, l volumeLayout) []byte {
	if l.src[0] == 0 && l.src[1] == 1 && !l.flip[0] {
		if !l.flip[1] {
			return raw
		}
		out := make([]byte, len(raw))
		rowBytes := cols * bpv
		for j := 0; j < rows; j++ {
			copy(out[j*rowBytes:(j+1)*rowBytes], raw[(rows-1-j)*rowBytes:(rows-j)*rowBytes])
		}
		return out
	}
	plane := [2]int{cols, rows}
	d0, d1 := plane[l.src[0]], plane[l.src[1]]
	out := make([]byte, len(raw))
	o := 0
	for y := 0; y < d1; y++ {
		for x := 0; x < d0; x++ {
			var s [2]int
			s[l.src[0]], s[l.src[1]] = x, y
			if l.flip[0] {
				s[l.src[0]] = d0 - 1 - x
			}
			if l.flip[1] {
				s[l.src[1]] = d1 - 1 - y
			}
			i := (s[1]*cols + s[0]) * bpv
			copy(out[o:o+bpv], raw[i:i+bpv])
			o += bpv
		}
	}
	return out
}

// writeReoriented writes a whole source volume (raw layout, slice-major) in
// the layout's output order.
func writeReoriented(w io.Writer, vol []byte, srcDims [3]int, l volumeLayout, bpv int) error {
	var outDims [3]int
	for j := 0; j < 3; j++ {
		outDims[j] = srcDims[l.src[j]]
	}
	row := make([]byte, outDims[0]*bpv)
	for z := 0; z < outDims[2]; z++ {
		for y := 0; y < outDims[1]; y++ {
			for x := 0; x < outDims[0]; x++ {
				s := l.sourceIndex([3]int{x, y, z}, srcDims)
				i := ((s[2]*srcDims[1]+s[1])*srcDims[0] + s[0]) * bpv
				copy(row[x*bpv:(x+1)*bpv], vol[i:i+bpv])
			}
			if _, err := w.Write(row); err != nil {
				return err
			}
		}
	}
	return nil
}

// orderedSlices makes slices 0..n-1 on workers goroutines and hands them to
// consume strictly in order, never more than window slices ahead of it.
// produce's panics become errors (a decoder fault on a malformed file must
// fail that volume, not the application).
func orderedSlices(ctx context.Context, n, workers, window int,
	produce func(i int) ([]byte, error), consume func(i int, b []byte) error) error {
	type result struct {
		b   []byte
		err error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([]chan result, n)
	for i := range results {
		results[i] = make(chan result, 1)
	}
	slots := make(chan struct{}, max(1, window))
	jobs := make(chan int)
	go func() {
		defer close(jobs)
		for i := 0; i < n; i++ {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			select {
			case jobs <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
	var wg sync.WaitGroup
	for range max(1, min(workers, n)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer lowerWorkerPriority()()
			for i := range jobs {
				if ctx.Err() != nil {
					results[i] <- result{err: ctx.Err()}
					continue
				}
				b, err := safeSlice(i, produce)
				results[i] <- result{b, err}
			}
		}()
	}
	var err error
	for i := 0; i < n && err == nil; i++ {
		select {
		case r := <-results[i]:
			if r.err != nil {
				err = r.err
			} else {
				err = consume(i, r.b)
			}
			<-slots
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	cancel()
	wg.Wait()
	return err
}

func safeSlice(i int, produce func(int) ([]byte, error)) (b []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("slice %d: panic: %v\n%s", i+1, r, debug.Stack())
		}
	}()
	return produce(i)
}

// niftiRunOptions are a run's choices.
type niftiRunOptions struct {
	gz      bool // .nii.gz rather than .nii
	sidecar bool // a .json sidecar beside each file
}

// writeNiftiVolume writes v into outDir as <name>.nii[.gz], with its
// companions (the sidecar, a diffusion file's .bval and .bvec). onSlice is
// called once per slice written (from the calling goroutine). The companions
// are put in place before the volume and removed again if it fails, so a
// volume that exists always has its companions beside it.
func writeNiftiVolume(ctx context.Context, v *niftiVolume, outDir string, opts niftiRunOptions, workers int, onSlice func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	path := filepath.Join(outDir, v.name+niftiExt(opts.gz))
	companions, err := niftiCompanions(v, opts.sidecar)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(outDir, ".dicomqr-nifti-*.partial")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	var placed []string
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmpName)
			for _, p := range placed {
				os.Remove(p)
			}
		}
	}()
	// Every unit of CPU work — decoding a slice, deflating a block — holds one
	// of workers tokens, so the two pools together never exceed the allowance.
	tokens := newCPUTokens(workers)
	bw := bufio.NewWriterSize(tmp, 1<<20)
	var w io.Writer = bw
	var zw *parallelGzip
	if opts.gz {
		zw = newParallelGzip(bw, niftiGzipLevel, niftiGzipBlock, tokens, 2*workers)
		w = zw
	}
	if _, err = w.Write(niftiHeader(v)); err != nil {
		return err
	}

	// A multi-frame file (an NM reconstruction) is read once, its frames
	// decoded across the pool's share of cores.
	var shared *niftiFrames
	if v.slices[0].frames > 1 {
		if shared, err = loadNiftiFrames(v.slices[0].path, newCPUTokens(workers-1)); err != nil {
			return err
		}
	}
	bpv := v.dtype.bytes()
	sliceBytes := v.rows * v.cols * bpv
	// A layout keeping slices whole re-orders each slice's plane as it is
	// made; one that moves the slice axis re-orders the assembled volume.
	plane := rawLayout
	if v.layout.keepsSlices() {
		plane = v.layout
	}
	encode := func(k int) ([]byte, error) {
		defer tokens.hold()()
		s := v.slices[k]
		frames := shared
		if frames == nil {
			var lerr error
			if frames, lerr = loadNiftiFrames(s.path, nil); lerr != nil {
				return nil, fmt.Errorf("%s: %w", filepath.Base(s.path), lerr)
			}
		}
		nf, ferr := frames.frame(s.frame)
		if ferr != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(s.path), ferr)
		}
		vals, verr := frameValues(nf, s.bits, v.rows, v.cols)
		if verr != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(s.path), verr)
		}
		raw := make([]byte, sliceBytes)
		encodeNiftiValues(vals, v.dtype, s.slope, s.inter, raw)
		return remapPlane(raw, v.cols, v.rows, bpv, plane), nil
	}

	// A 4-D file is its volumes one after another; slices holds them in the
	// same order, nz each.
	nz, nt := v.sliceCount(), v.volumes()
	window := 2 * workers
	if v.layout.keepsSlices() {
		err = orderedSlices(ctx, nz*nt, workers, window, func(i int) ([]byte, error) {
			t, z := i/nz, i%nz
			if v.layout.flip[2] {
				z = nz - 1 - z
			}
			return encode(t*nz + z)
		}, func(_ int, b []byte) error {
			_, werr := w.Write(b)
			onSlice()
			return werr
		})
	} else {
		vol := make([]byte, int64(sliceBytes)*int64(nz))
		for t := 0; t < nt && err == nil; t++ {
			err = orderedSlices(ctx, nz, workers, window, func(k int) ([]byte, error) {
				return encode(t*nz + k)
			}, func(k int, b []byte) error {
				copy(vol[k*sliceBytes:], b)
				onSlice()
				return nil
			})
			if err == nil {
				err = writeReoriented(w, vol, v.srcDims, v.layout, bpv)
			}
		}
	}
	if err != nil {
		return err
	}
	if zw != nil {
		if err = zw.Close(); err != nil {
			return err
		}
	}
	if err = bw.Flush(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	for _, c := range companions {
		p := filepath.Join(outDir, v.name+c.ext)
		if err = writeFileReplacing(p, c.data); err != nil {
			return err
		}
		placed = append(placed, p)
	}
	return os.Rename(tmpName, path)
}

// niftiCompanion is a small file written beside a volume.
type niftiCompanion struct {
	ext  string
	data []byte
}

// niftiCompanions builds a volume's companions: the JSON sidecar when asked
// for, and FSL's .bval and .bvec for a diffusion file, which are part of it
// whatever the sidecar setting — without them its volumes cannot be told
// apart.
func niftiCompanions(v *niftiVolume, sidecar bool) ([]niftiCompanion, error) {
	var out []niftiCompanion
	if sidecar {
		src := v.leadPath
		if src == "" {
			src = v.slices[0].path
		}
		ds, err := readDicomHeader(src)
		if err != nil {
			return nil, fmt.Errorf("reading %s for the sidecar: %w", filepath.Base(src), err)
		}
		out = append(out, niftiCompanion{".json", niftiSidecarJSON(&ds, v)})
	}
	if v.bvals != nil {
		bval, bvec := fslGradientFiles(v.bvals, v.bvecs)
		out = append(out, niftiCompanion{".bval", bval}, niftiCompanion{".bvec", bvec})
	}
	return out, nil
}

// fslGradientFiles formats b-values and vectors as FSL reads them: one line
// of b-values; three lines of vectors, x, y and z, one column per volume; six
// significant digits, as dcm2niix writes them.
func fslGradientFiles(bvals []float64, bvecs [][3]float64) (bval, bvec []byte) {
	num := func(f float64) string {
		if f == 0 {
			return "0" // never "-0"
		}
		return strconv.FormatFloat(f, 'g', 6, 64)
	}
	line := func(n int, at func(i int) float64) []byte {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = num(at(i))
		}
		return []byte(strings.Join(parts, " ") + "\n")
	}
	bval = line(len(bvals), func(i int) float64 { return bvals[i] })
	for c := 0; c < 3; c++ {
		bvec = append(bvec, line(len(bvecs), func(i int) float64 { return bvecs[i][c] })...)
	}
	return bval, bvec
}

// writeFileReplacing writes data to path through a temporary file renamed
// into place, so a reader never sees half of it.
func writeFileReplacing(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".dicomqr-nifti-*.partial")
	if err != nil {
		return err
	}
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// niftiExt is the file extension a run writes.
func niftiExt(gz bool) string {
	if gz {
		return ".nii.gz"
	}
	return ".nii"
}

// niftiFailure is one volume that could not be written.
type niftiFailure struct {
	name string
	err  error
}

// niftiRunResult is what a run did.
type niftiRunResult struct {
	written  int
	failed   []niftiFailure
	canceled bool
}

// runNiftiConversion writes every planned volume into outDir, one after
// another. A volume that fails is reported and the run goes on; a cancel
// stops it, leaving whole files only. onVolume (may be nil) is called with
// each volume's index as it starts, onSlice once per slice written, both from
// the calling goroutine.
func runNiftiConversion(ctx context.Context, plan niftiPlan, outDir string, opts niftiRunOptions,
	onVolume func(i int), onSlice func()) niftiRunResult {
	var res niftiRunResult
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		for _, v := range plan.volumes {
			res.failed = append(res.failed, niftiFailure{v.name, err})
		}
		return res
	}
	workers := niftiWorkerCount()
	for i, v := range plan.volumes {
		if ctx.Err() != nil {
			res.canceled = true
			break
		}
		if onVolume != nil {
			onVolume(i)
		}
		name := v.name + niftiExt(opts.gz)
		err := writeNiftiVolume(ctx, v, outDir, opts, workers, onSlice)
		if err != nil {
			if ctx.Err() != nil {
				res.canceled = true
				break
			}
			logWarn("nifti: %s failed: %v", name, err)
			res.failed = append(res.failed, niftiFailure{name, err})
			continue
		}
		res.written++
	}
	return res
}
