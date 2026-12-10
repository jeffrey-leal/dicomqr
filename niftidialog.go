package main

// Convert to NIfTI (Local Browse right-click, on a series or a study): a
// window that reads the headers and shows the plan — every file that will be
// written, with its dimensions, voxel type and any caution, and every series
// or part of one that will not be, with why — then writes it in a run window.
//
// The shape is the Modification dialog's: an owned window blocking the main
// one (the run reads from the download folder that window manages), an output
// folder of its own (Settings.NiftiOutputDir — user decision 2026-12-10) used
// without a picker once set and never inside the download folder, a named
// export folder under it, and a run window that closes itself on a clean
// finish, its summary going to the Local Browse status line.

import (
	"context"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
)

// showNiftiDialog opens the plan window for files, the local files of one
// series or study node (nodeLabel names it). report receives the summary of
// a run that finished cleanly (UI goroutine; nil discards it).
func showNiftiDialog(w fyne.Window, cfg *Settings, nodeLabel string, files []string, report func(string)) {
	if len(files) == 0 {
		dialog.ShowInformation("Convert to NIfTI", "There are no local files to convert.", w)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	var win fyne.Window

	readBar := widget.NewProgressBar()
	readLbl := widget.NewLabel(fmt.Sprintf("Reading %d file headers…", len(files)))
	planArea := container.NewStack(container.NewVBox(readBar, readLbl))

	// Output: <output folder>\<export folder name>\<volume>.nii[.gz].
	exportNameEntry := widget.NewEntry()
	exportNameEntry.SetText("nifti-" + time.Now().Format("20060102-150405"))
	chosenOutDir := cfg.NiftiOutputDir
	outDirLabel := widget.NewLabel("")
	outDirLabel.Truncation = fyne.TextTruncateEllipsis
	setOutDirLabel := func() {
		if chosenOutDir == "" {
			outDirLabel.SetText("(not set — you will be asked on Convert…)")
		} else {
			outDirLabel.SetText(chosenOutDir)
		}
	}
	setOutDirLabel()
	// NIfTI files are never written into the download folder: it holds DICOM
	// only, and its index is the application's.
	validOutDir := func(dir string) bool {
		if pathWithinDir(dir, cfg.DownloadDir) {
			dialog.ShowError(fmt.Errorf(
				"the output folder must be outside the download folder (%s), which holds DICOM files only", cfg.DownloadDir), win)
			return false
		}
		return true
	}
	// The first folder chosen while none is configured becomes the default;
	// a later Change… applies to this run only, as in the Modification dialog.
	rememberFirstOutDir := func(dir string) {
		if cfg.NiftiOutputDir != "" {
			return
		}
		cfg.NiftiOutputDir = dir
		if err := saveSettingsE(*cfg); err != nil {
			dialog.ShowError(fmt.Errorf("saving the default NIfTI output folder: %w", err), win)
		}
	}
	changeOutDirBtn := widget.NewButton("Change…", func() {
		start := chosenOutDir
		go func() {
			dir, ok := browseFolder(win.Title(), "Choose output folder for NIfTI files", start)
			if !ok {
				return
			}
			postUI(func() {
				if !validOutDir(dir) {
					return
				}
				rememberFirstOutDir(dir)
				chosenOutDir = dir
				setOutDirLabel()
			})
		}()
	})
	gzCheck := widget.NewCheck("Compress (.nii.gz)", nil)
	gzCheck.SetChecked(!cfg.NiftiUncompressed)
	sidecarCheck := widget.NewCheck("Write a JSON sidecar (.json) beside each file", nil)
	sidecarCheck.SetChecked(!cfg.NiftiNoSidecar)
	outputNote := widget.NewLabel("Each volume is one file in <output folder>\\<export folder name>, named after its series " +
		"number and description. A series that holds several volumes gets one file for each, told apart by a suffix: " +
		"_e1, _e2 for echoes, _b800 for a b-value, _ax, _cor, _sag for the planes of a localiser. A dynamic PET series " +
		"is one 4-D file of its time frames, and a diffusion series one 4-D file with its .bval and .bvec. The sidecar " +
		"holds acquisition details under dcm2niix's key names — never a name, ID, date or UID.")
	outputNote.TextStyle = fyne.TextStyle{Italic: true}
	outputNote.Wrapping = fyne.TextWrapWord
	outputSection := prefSection("Output",
		widget.NewForm(
			widget.NewFormItem("Export folder name", exportNameEntry),
			widget.NewFormItem("Output folder", container.NewBorder(nil, nil, nil, changeOutDirBtn, outDirLabel)),
			widget.NewFormItem("Compression", gzCheck),
			widget.NewFormItem("Sidecar", sidecarCheck),
		),
		outputNote)

	cancelBtn := widget.NewButton("Cancel", func() { win.Close() })
	convertBtn := widget.NewButton("Convert…", nil)
	convertBtn.Importance = widget.HighImportance
	convertBtn.Disable()

	var plan niftiPlan // set on the UI goroutine once planned
	showPlan := func() {
		planArea.Objects = []fyne.CanvasObject{niftiPlanContent(plan, gzCheck.Checked)}
		planArea.Refresh()
	}
	gzCheck.OnChanged = func(bool) {
		if plan.volumes != nil || plan.skipped != nil || plan.unreadable > 0 {
			showPlan()
		}
	}

	convertBtn.OnTapped = func() {
		exportName := strings.TrimSpace(exportNameEntry.Text)
		if exportName == "" {
			dialog.ShowError(fmt.Errorf("enter an export folder name"), win)
			return
		}
		if err := validateExportFolderName(exportName); err != nil {
			dialog.ShowError(err, win)
			return
		}
		opts := niftiRunOptions{gz: gzCheck.Checked, sidecar: sidecarCheck.Checked}
		runPlan := plan
		startRun := func(outBase string) {
			if !validOutDir(outBase) {
				return
			}
			root := filepath.Join(outBase, exportName)
			begin := func() {
				win.Close()
				showNiftiRunWindow(w, runPlan, root, opts, report)
			}
			if entries, err := os.ReadDir(root); err == nil && len(entries) > 0 {
				dialog.ShowConfirm("Export folder exists",
					fmt.Sprintf("%s\nalready exists and is not empty. Files with the same names will be replaced. Continue?", root),
					func(ok bool) {
						if ok {
							begin()
						}
					}, win)
				return
			}
			begin()
		}
		if chosenOutDir != "" {
			startRun(chosenOutDir)
			return
		}
		go func() {
			dir, ok := browseFolder(win.Title(), "Choose output folder for NIfTI files", "")
			if !ok {
				return
			}
			postUI(func() {
				if !validOutDir(dir) {
					return
				}
				rememberFirstOutDir(dir)
				chosenOutDir = dir
				setOutDirLabel()
				startRun(dir)
			})
		}()
	}

	minWidth := canvas.NewRectangle(color.Transparent)
	minWidth.SetMinSize(fyne.NewSize(600, 0))
	win = openOwnedWindow(fyne.CurrentApp(), windowSpec{
		Title:    "Convert to NIfTI — " + nodeLabel,
		Size:     fyne.NewSize(720, 640),
		Place:    "nifti",
		Parent:   w,
		Blocking: true,
		OnClosed: cancel,
	}, func(fyne.Window) fyne.CanvasObject {
		body := container.NewVScroll(container.New(
			layout.NewCustomPaddedLayout(modEditorMargin, modEditorMargin, modEditorMargin,
				max(modEditorMargin, scrollGutterWidth())),
			container.NewVBox(planArea, outputSection)))
		body.SetMinSize(fyne.NewSize(0, 240))
		buttonRow := container.NewBorder(
			widget.NewSeparator(), nil, nil, nil,
			container.New(
				layout.NewCustomPaddedLayout(modEditorMargin, modEditorMargin, modEditorMargin, modEditorMargin),
				container.NewHBox(layout.NewSpacer(), cancelBtn, convertBtn)),
		)
		return container.NewStack(minWidth, container.NewBorder(nil, buttonRow, nil, nil, body))
	})

	go func() {
		read := readNiftiFiles(ctx, files, func(done, total int) {
			postUI(func() {
				readBar.SetValue(float64(done) / float64(max(total, 1)))
				readLbl.SetText(fmt.Sprintf("Reading file headers: %d of %d", done, total))
			})
		})
		if read == nil {
			return // the window was closed
		}
		planned := planNifti(read)
		logInfo("nifti: planned %d file(s) to write from %d input file(s); %d group(s) not converted, %d unreadable",
			len(planned.volumes), len(files), len(planned.skipped), planned.unreadable)
		postUI(func() {
			if ctx.Err() != nil {
				return
			}
			plan = planned
			showPlan()
			if len(plan.volumes) > 0 {
				convertBtn.Enable()
			}
		})
	}()
}

// niftiPlanContent shows a plan: a summary line, every file to be written, and
// every group of images that will not be.
func niftiPlanContent(plan niftiPlan, gz bool) fyne.CanvasObject {
	wrap := func(text string, style fyne.TextStyle) *widget.Label {
		l := widget.NewLabel(text)
		l.Wrapping = fyne.TextWrapWord
		l.TextStyle = style
		return l
	}
	var objs []fyne.CanvasObject
	objs = append(objs, wrap(niftiPlanSummary(plan), fyne.TextStyle{}))

	if len(plan.volumes) > 0 {
		var rows []fyne.CanvasObject
		for _, v := range plan.volumes {
			rows = append(rows, boldLabel(v.name+niftiExt(gz)), wrap(niftiVolumeDetail(v), fyne.TextStyle{}))
			for _, note := range v.notes {
				rows = append(rows, wrap(note, fyne.TextStyle{Italic: true}))
			}
		}
		objs = append(objs, prefSection("Files to write", rows...))
	}

	if len(plan.skipped) > 0 || plan.unreadable > 0 {
		var rows []fyne.CanvasObject
		for _, s := range plan.skipped {
			rows = append(rows, wrap(niftiSkipText(s), fyne.TextStyle{}))
		}
		if plan.unreadable > 0 {
			rows = append(rows, wrap(fmt.Sprintf("%d file(s) could not be read as DICOM.", plan.unreadable), fyne.TextStyle{}))
		}
		objs = append(objs, prefSection("Not converted", rows...))
	}
	return container.NewVBox(objs...)
}

// niftiPlanSummary is the plan in one sentence.
func niftiPlanSummary(plan niftiPlan) string {
	if len(plan.volumes) == 0 {
		return "Nothing here can be converted to a NIfTI volume — see below for why."
	}
	var bytes int64
	for _, v := range plan.volumes {
		bytes += v.voxelBytes()
	}
	s := fmt.Sprintf("%d file(s) to write, %s of voxels before compression.", len(plan.volumes), formatBytes(bytes))
	if n := len(plan.skipped); n > 0 || plan.unreadable > 0 {
		s += " Some images will not be converted; they are listed below with the reason."
	}
	return s
}

// niftiVolumeDetail describes one planned file: where it comes from, its
// grid, voxel size, type and scaling.
func niftiVolumeDetail(v *niftiVolume) string {
	from := v.series
	if v.label != "" {
		from += " — " + v.label
	}
	num := func(f float64) string { return strconv.FormatFloat(f, 'g', 4, 64) }
	kind := v.dtype.name
	switch {
	case v.toFloat:
		kind += ", rescaled slice by slice"
	case v.sclSlope != 1 || v.sclInter != 0:
		kind += fmt.Sprintf(", rescale slope %s, intercept %s",
			strconv.FormatFloat(v.sclSlope, 'g', -1, 64), strconv.FormatFloat(v.sclInter, 'g', -1, 64))
	}
	grid := fmt.Sprintf("%d × %d × %d voxels of %s × %s × %s mm",
		v.dims[0], v.dims[1], v.dims[2], num(v.pixdim[0]), num(v.pixdim[1]), num(v.pixdim[2]))
	if v.volumes() > 1 {
		grid += fmt.Sprintf(", %d %s", v.volumes(), v.fourth)
		if v.bvals != nil {
			grid += " (b = " + distinctBValues(v.bvals) + "; .bval and .bvec beside it)"
		}
	}
	return fmt.Sprintf("From %s. %s, %s, %s.", from, grid, kind, formatBytes(v.voxelBytes()))
}

// distinctBValues lists a diffusion file's b-values once each, in order.
func distinctBValues(bvals []float64) string {
	seen := map[float64]bool{}
	var out []string
	for _, b := range bvals {
		if !seen[b] {
			seen[b] = true
			out = append(out, trimNumber(b))
		}
	}
	return strings.Join(out, ", ")
}

// niftiSkipText is one group not converted. A refusal's reason is a clause
// about the group ("its slice spacing is uneven …"); a skip's names what the
// images are.
func niftiSkipText(s niftiSkip) string {
	if s.refused {
		return fmt.Sprintf("%s: not converted, because %s.", s.series, s.reason)
	}
	return fmt.Sprintf("%s: %d image(s) left out — %s.", s.series, s.images, s.reason)
}

// niftiRunSummary is a finished run's message, and whether it must be read
// before the window closes: anything but every planned file written does.
func niftiRunSummary(res niftiRunResult, planned int, outDir string) (msg string, review bool) {
	switch {
	case len(res.failed) > 0 && res.canceled:
		return fmt.Sprintf("Cancelled: %d of %d file(s) written to %s, %d could not be written.",
			res.written, planned, outDir, len(res.failed)), true
	case len(res.failed) > 0:
		return fmt.Sprintf("%d of %d file(s) written to %s; %d could not be written.",
			res.written, planned, outDir, len(res.failed)), true
	case res.canceled:
		return fmt.Sprintf("Cancelled: %d of %d file(s) written to %s. The file being written when it stopped was not kept.",
			res.written, planned, outDir), true
	case res.written < planned:
		return fmt.Sprintf("%d of %d file(s) written to %s.", res.written, planned, outDir), true
	}
	return fmt.Sprintf("%d file(s) written to %s.", res.written, outDir), false
}

// showNiftiRunWindow writes plan into outDir with progress and Cancel, then
// closes with the summary going to report, or — when there is anything to
// read — stays open to show it.
func showNiftiRunWindow(w fyne.Window, plan niftiPlan, outDir string, opts niftiRunOptions, report func(string)) {
	total := plan.totalSlices()
	nVol := len(plan.volumes)
	bar := widget.NewProgressBar()
	status := widget.NewLabel(fmt.Sprintf("Writing %d file(s)…", nVol))
	status.Wrapping = fyne.TextWrapWord
	cancelBtn := widget.NewButton("Cancel", nil)
	openBtn := widget.NewButton("Open folder", func() { go exec.Command("explorer", outDir).Start() })
	openBtn.Hide()
	content := container.NewVBox(bar, status, widget.NewSeparator(),
		container.NewHBox(layout.NewSpacer(), openBtn, cancelBtn))

	ctx, cancel := context.WithCancel(context.Background())
	running := true // UI goroutine only
	requestCancel := func() {
		cancel()
		cancelBtn.Disable()
		status.SetText("Cancelling…")
	}
	cancelBtn.OnTapped = requestCancel

	win := openOwnedWindow(fyne.CurrentApp(), windowSpec{
		Title:    "Converting to NIfTI",
		Size:     fyne.NewSize(520, 200),
		Place:    "nifti-run",
		Parent:   w,
		Blocking: true,
		OnClosed: cancel,
	}, func(fyne.Window) fyne.CanvasObject {
		return container.New(
			layout.NewCustomPaddedLayout(modEditorMargin, modEditorMargin, modEditorMargin, modEditorMargin),
			content)
	})
	// X during a run asks, then cancels and keeps the window for the summary.
	win.SetCloseIntercept(func() {
		if !running {
			win.Close()
			return
		}
		dialog.ShowConfirm("Cancel the conversion?",
			"The conversion is still running. Cancel it?\n\nFiles already written are kept; the one being written is not.",
			func(ok bool) {
				if ok && running {
					requestCancel()
				}
			}, win)
	})

	go func() {
		logInfo("nifti: writing %d file(s), %d slices → %s", nVol, total, outDir)
		var slices, volume atomic.Int64
		shownSlices, shownVolume := int64(-1), int64(-1)
		publish := func() {
			s, v := slices.Load(), volume.Load()
			if s == shownSlices && v == shownVolume {
				return
			}
			shownSlices, shownVolume = s, v
			postUI(func() {
				bar.SetValue(float64(s) / float64(max(total, 1)))
				if ctx.Err() == nil && int(v) < nVol {
					status.SetText(fmt.Sprintf("Writing %s (%d of %d)…", plan.volumes[v].name+niftiExt(opts.gz), v+1, nVol))
				}
			})
		}
		stop := startPacedProgress(scanProgressInterval, publish)
		res := runNiftiConversion(ctx, plan, outDir, opts,
			func(i int) { volume.Store(int64(i)) },
			func() { slices.Add(1) })
		stop()
		logInfo("nifti: finished — %d written, %d failed, cancelled=%v → %s", res.written, len(res.failed), res.canceled, outDir)
		done := slices.Load()
		postUI(func() {
			running = false
			bar.SetValue(float64(done) / float64(max(total, 1)))
			msg, review := niftiRunSummary(res, nVol, outDir)
			if !review {
				if report != nil {
					report("NIfTI: " + msg)
				}
				win.Close()
				return
			}
			if len(res.failed) > 0 {
				win.SetContent(niftiFailureContent(msg, res, outDir, win.Close))
				win.Resize(fyne.NewSize(640, 420))
				return
			}
			status.SetText(msg)
			if res.written > 0 {
				openBtn.Show()
			}
			cancelBtn.SetText("Close")
			cancelBtn.OnTapped = win.Close
			cancelBtn.Enable()
		})
	}()
}

// niftiFailureContent replaces the progress view when any file failed: the
// summary, then each failed file with the first line of its error (the
// Activity Log has the rest).
func niftiFailureContent(msg string, res niftiRunResult, outDir string, onClose func()) fyne.CanvasObject {
	head := widget.NewLabel(msg)
	head.Wrapping = fyne.TextWrapWord
	var rows []fyne.CanvasObject
	for _, f := range res.failed {
		text, _, _ := strings.Cut(f.err.Error(), "\n")
		l := widget.NewLabel(f.name + ": " + text)
		l.Wrapping = fyne.TextWrapWord
		rows = append(rows, l)
	}
	hint := widget.NewLabel("The Activity Log (Help menu) has the full error for each file.")
	hint.TextStyle = fyne.TextStyle{Italic: true}
	hint.Wrapping = fyne.TextWrapWord
	buttons := container.NewHBox(layout.NewSpacer())
	if res.written > 0 {
		buttons.Add(widget.NewButton("Open folder", func() { go exec.Command("explorer", outDir).Start() }))
	}
	buttons.Add(widget.NewButton("Close", onClose))
	return container.New(
		layout.NewCustomPaddedLayout(modEditorMargin, modEditorMargin, modEditorMargin, modEditorMargin),
		container.NewBorder(
			container.NewVBox(head, widget.NewSeparator()),
			container.NewVBox(hint, widget.NewSeparator(), buttons),
			nil, nil,
			container.NewVScroll(container.NewVBox(rows...))))
}
