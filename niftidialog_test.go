package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

// TestNiftiWindowsEndToEnd drives both windows on a small CT stack: the plan
// window reads the headers and shows the file it will write, and the run
// window writes it, reports, and closes itself.
func TestNiftiWindowsEndToEnd(t *testing.T) {
	a := test.NewApp()
	resetOwnedWindows(t)
	src, out := t.TempDir(), t.TempDir()
	var paths []string
	for inst := 1; inst <= 3; inst++ {
		p := filepath.Join(src, fmt.Sprintf("s%d.dcm", inst))
		writeSliceFixture(t, p, sliceFixture{
			series: "1.2.3.9", desc: "Arterial 3.0", number: "4", modality: "CT", instance: inst,
			iop: [6]float64{1, 0, 0, 0, 1, 0}, ipp: [3]float64{0, 0, float64(inst) * 2},
			rows: 2, cols: 3, bitsStored: 12, highBit: 11, slope: "1", intercept: "-1024",
			samples: make([]uint16, 6),
		})
		paths = append(paths, p)
	}
	var parent fyne.Window
	onUI(func() { parent = a.NewWindow("parent") })
	defer onUI(func() { parent.Close() })

	cfg := &Settings{DownloadDir: src}
	onUI(func() { showNiftiDialog(parent, cfg, "Arterial 3.0", paths, nil) })
	var planWin fyne.Window
	ownedMu.Lock()
	if kids := ownedWindows[parent]; kids != nil && len(kids.children) == 1 {
		planWin = kids.children[0]
	}
	ownedMu.Unlock()
	if planWin == nil {
		t.Fatal("the plan window did not open as the parent's only child")
	}
	waitForLabel(t, planWin, "1 file(s) to write")
	waitForLabel(t, planWin, "4_Arterial_3.0.nii.gz")
	onUI(planWin.Close)

	plan := planNifti(readNiftiFiles(context.Background(), paths, nil))
	root := filepath.Join(out, "nifti-test")
	reported := make(chan string, 1)
	onUI(func() {
		showNiftiRunWindow(parent, plan, root, niftiRunOptions{gz: true, sidecar: true}, func(s string) { reported <- s })
	})
	select {
	case msg := <-reported:
		if !strings.Contains(msg, "1 file(s) written") {
			t.Errorf("reported %q", msg)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the run window never reported")
	}
	onUI(func() {}) // the post that reported also closes the window
	if n := ownedChildCount(parent); n != 0 {
		t.Errorf("%d windows still open after a clean run", n)
	}
	if _, err := os.Stat(filepath.Join(root, "4_Arterial_3.0.nii.gz")); err != nil {
		t.Error(err)
	}
}

// waitForLabel waits until a label in win starts with prefix.
func waitForLabel(t *testing.T, win fyne.Window, prefix string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		found := false
		onUI(func() {
			walkObjects(t, win.Content(), func(o fyne.CanvasObject) {
				if l, ok := o.(*widget.Label); ok && strings.HasPrefix(l.Text, prefix) {
					found = true
				}
			})
		})
		if found {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no label starting %q appeared", prefix)
}

// TestNiftiRunSummaryReview: the run window closes by itself only when every
// planned file was written; a cancel, a failure or a shortfall keeps it open.
func TestNiftiRunSummaryReview(t *testing.T) {
	fail := []niftiFailure{{"a.nii.gz", errors.New("boom")}}
	cases := []struct {
		name   string
		res    niftiRunResult
		review bool
		has    string
	}{
		{"clean", niftiRunResult{written: 3}, false, "3 file(s) written"},
		{"failed", niftiRunResult{written: 2, failed: fail}, true, "1 could not be written"},
		{"cancelled", niftiRunResult{written: 1, canceled: true}, true, "Cancelled: 1 of 3"},
		{"cancelled and failed", niftiRunResult{written: 1, failed: fail, canceled: true}, true, "Cancelled"},
		{"short", niftiRunResult{written: 2}, true, "2 of 3"},
	}
	for _, c := range cases {
		msg, review := niftiRunSummary(c.res, 3, `D:\out\nifti-1`)
		if review != c.review || !strings.Contains(msg, c.has) {
			t.Errorf("%s: %q review=%v, want review=%v containing %q", c.name, msg, review, c.review, c.has)
		}
	}
}

// TestNiftiSkipText: a refusal's reason is a clause about the group, a skip's
// names the images; both read as sentences.
func TestNiftiSkipText(t *testing.T) {
	got := niftiSkipText(niftiSkip{series: "Monitoring (3)", images: 20, refused: true,
		reason: "its 20 images are all at one slice position: a series in time, not a volume"})
	if got != "Monitoring (3): not converted, because its 20 images are all at one slice position: a series in time, not a volume." {
		t.Errorf("refusal: %q", got)
	}
	got = niftiSkipText(niftiSkip{series: "Dose Report (999)", images: 1, reason: "not an image (a report, document or presentation state)"})
	if got != "Dose Report (999): 1 image(s) left out — not an image (a report, document or presentation state)." {
		t.Errorf("skip: %q", got)
	}
}
