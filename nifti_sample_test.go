package main

import (
	"bufio"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestSampleNiftiConvert converts real series for comparison with dcm2niix,
// whose layout the converter reproduces (user decision 2026-12-10). Opt-in:
//
//	DICOMQR_NIFTI_SAMPLE=<cases file> DICOMQR_NIFTI_OUT=<folder> \
//	  go test -tags "openjpeg jpeglossless" -run TestSampleNiftiConvert -v .
//
// Each line of the cases file is "name|folder"; every file under the folder
// is planned and converted into <DICOMQR_NIFTI_OUT>/<name>. The plan and the
// time each case took are logged, and each file gets its JSON sidecar;
// DICOMQR_NIFTI_NOGZ=1 writes .nii instead of
// .nii.gz, which is how the cost of compression is measured. The
// voxel-for-voxel comparison against
// dcm2niix's output is a nibabel script outside the repository, since it needs
// dcm2niix's files to compare with.
func TestSampleNiftiConvert(t *testing.T) {
	list, outRoot := os.Getenv("DICOMQR_NIFTI_SAMPLE"), os.Getenv("DICOMQR_NIFTI_OUT")
	if list == "" || outRoot == "" {
		t.Skip("set DICOMQR_NIFTI_SAMPLE and DICOMQR_NIFTI_OUT to convert sample series")
	}
	f, err := os.Open(list)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, folder, ok := strings.Cut(line, "|")
		if !ok {
			t.Fatalf("bad line %q", line)
		}
		t.Run(name, func(t *testing.T) {
			var paths []string
			filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					paths = append(paths, p)
				}
				return nil
			})
			start := time.Now()
			files := readNiftiFiles(context.Background(), paths, nil)
			plan := planNifti(files)
			planned := time.Since(start)
			for _, v := range plan.volumes {
				t.Logf("volume %s: %v × %d %s × %s, voxel %.4g×%.4g×%.4g mm, layout %+v, scl %g/%g, pixdim4 %g, bvals %v, %d notes %q",
					v.name, v.dims, v.volumes(), v.fourth, v.dtype.name, v.pixdim[0], v.pixdim[1], v.pixdim[2], v.layout,
					v.sclSlope, v.sclInter, v.tStepSec, v.bvals, len(v.notes), v.notes)
			}
			for _, s := range plan.skipped {
				t.Logf("not converted: %s, %d image(s): %s (refused=%v)", s.series, s.images, s.reason, s.refused)
			}
			out := filepath.Join(outRoot, name)
			os.RemoveAll(out)
			var slices atomic.Int64
			start = time.Now()
			gz := os.Getenv("DICOMQR_NIFTI_NOGZ") == ""
			res := runNiftiConversion(context.Background(), plan, out, niftiRunOptions{gz: gz, sidecar: true}, nil, func() { slices.Add(1) })
			t.Logf("%d files read and planned in %v; %d volumes (%d slices) written in %v",
				len(paths), planned.Round(time.Millisecond), res.written, slices.Load(), time.Since(start).Round(time.Millisecond))
			for _, fl := range res.failed {
				t.Errorf("%s: %v", fl.name, fl.err)
			}
		})
	}
}
