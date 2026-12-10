package main

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	netdicom "github.com/algm/go-netdicom"
	catppuccin "github.com/catppuccin/fyne"
	sqweekdialog "github.com/sqweek/dialog"
)

// Theme pack values persisted in Settings.UITheme ("" = the stock Fyne theme).
// Each maps to a base fyne.Theme in themePackBase and a display label in
// themePackLabels.
const (
	themePackDefault   = ""
	themePackAdwaita   = "adwaita"
	themePackLatte     = "catppuccin-latte"
	themePackFrappe    = "catppuccin-frappe"
	themePackMacchiato = "catppuccin-macchiato"
	themePackMocha     = "catppuccin-mocha"
)

// themePackLabels maps pack values to the labels shown in the Preferences
// selector, in display order.
var themePackLabels = []struct{ pack, label string }{
	{themePackDefault, "Default"},
	{themePackAdwaita, "Adwaita"},
	{themePackLatte, "Catppuccin Latte (light)"},
	{themePackFrappe, "Catppuccin Frappé (dark)"},
	{themePackMacchiato, "Catppuccin Macchiato (dark)"},
	{themePackMocha, "Catppuccin Mocha (dark)"},
}

// themePackBase returns the base theme for a pack value. Unknown values (e.g.
// a hand-edited settings.json) fall back to the stock theme.
func themePackBase(pack string) fyne.Theme {
	switch pack {
	case themePackAdwaita:
		return adwaitaTheme{}
	case themePackLatte, themePackFrappe, themePackMacchiato, themePackMocha:
		t := catppuccin.New()
		switch pack {
		case themePackLatte:
			t.SetFlavor(catppuccin.Latte)
		case themePackFrappe:
			t.SetFlavor(catppuccin.Frappe)
		case themePackMacchiato:
			t.SetFlavor(catppuccin.Macchiato)
		case themePackMocha:
			t.SetFlavor(catppuccin.Mocha)
		}
		return t
	default:
		return theme.DefaultTheme()
	}
}

// themePackHasVariants reports whether the pack responds to the Light/Dark
// choice. The Catppuccin flavors are fixed palettes, so the variant radio is
// disabled while one is selected.
func themePackHasVariants(pack string) bool {
	return pack == themePackDefault || pack == themePackAdwaita
}

// appTheme wraps a base Fyne theme (the selected theme pack), forcing the
// configured Light/Dark variant and optionally overriding the font.
type appTheme struct {
	base     fyne.Theme
	font     fyne.Resource
	fontName string
	isDark   bool
	pack     string
}

func (t *appTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	// Force the configured variant rather than following the OS: the Theme
	// radio in Preferences is the single source of truth. Packs with a fixed
	// palette (Catppuccin flavors) ignore the variant entirely.
	v := fyne.ThemeVariant(theme.VariantLight)
	if t.isDark {
		v = theme.VariantDark
	}
	if name == theme.ColorNameButton {
		return distinctButtonColor(t.base.Color(theme.ColorNameBackground, v),
			t.base.Color(theme.ColorNameForeground, v), t.base.Color(name, v))
	}
	return t.base.Color(name, v)
}

// Ordinary (medium-importance) buttons have to read as buttons. Fyne gives
// them no border, only a fill, and the stock theme's fill barely differs from
// the background — #F5F5F5 on white in the light variant, #28292E on #171718 in
// the dark — so a button looked like a bold label (field-reported on the
// Modification window's PHI check and Review masking buttons). The fill is
// therefore moved a fixed step from the background toward the text colour,
// which works for every theme pack without knowing its palette, and keeps the
// button's text readable because the step is small. A pack whose own fill
// already stands out more keeps it. Only widget.Button reads ColorNameButton
// in Fyne 2.7.3, so nothing else changes; primary, danger and other
// importances have their own colours and are untouched.
const (
	buttonStepLight = 0.20 // light backgrounds: white → #DDDDDD with stock text
	buttonStepDark  = 0.16 // dark backgrounds: #171718 → #3A3A3B with stock text
)

// distinctButtonColor returns the button fill for a theme's background,
// foreground and own button colour.
func distinctButtonColor(bg, fg, own color.Color) color.Color {
	step := buttonStepLight
	if relativeLuminance(bg) < 0.5 {
		step = buttonStepDark
	}
	derived := mixColor(bg, fg, step)
	if contrastRatio(own, bg) >= contrastRatio(derived, bg) {
		return own
	}
	return derived
}

// mixColor moves a toward b by f (0 = a, 1 = b), fully opaque.
func mixColor(a, b color.Color, f float64) color.Color {
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	ch := func(x, y uint32) uint8 {
		return uint8((float64(x)*(1-f)+float64(y)*f)/257 + 0.5)
	}
	return color.NRGBA{R: ch(ar, br), G: ch(ag, bg), B: ch(ab, bb), A: 0xff}
}

// relativeLuminance is the WCAG 2 relative luminance of c, in [0, 1].
func relativeLuminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		s := float64(v) / 0xffff
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// contrastRatio is the WCAG 2 contrast ratio between two colours, in [1, 21].
func contrastRatio(a, b color.Color) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func (t *appTheme) Font(style fyne.TextStyle) fyne.Resource {
	// Always delegate monospace requests to the base theme so that
	// TextStyle{Monospace: true} renders with a proper fixed-width font
	// regardless of which proportional font the user has selected.
	if t.font != nil && !style.Monospace {
		return t.font
	}
	return t.base.Font(style)
}

func (t *appTheme) Icon(name fyne.ThemeIconName) fyne.Resource {
	return t.base.Icon(name)
}

func (t *appTheme) Size(name fyne.ThemeSizeName) float32 {
	return t.base.Size(name)
}

func newAppTheme(isDark bool, pack string) *appTheme {
	return &appTheme{isDark: isDark, pack: pack, base: themePackBase(pack)}
}

func systemFontDirs() []string {
	switch runtime.GOOS {
	case "windows":
		windir := os.Getenv("WINDIR")
		if windir == "" {
			windir = `C:\Windows`
		}
		return []string{filepath.Join(windir, "Fonts")}
	case "darwin":
		return []string{"/Library/Fonts", "/System/Library/Fonts"}
	default:
		return []string{"/usr/share/fonts", "/usr/local/share/fonts"}
	}
}

func listSystemFonts() []string {
	seen := map[string]bool{}
	var names []string
	for _, dir := range systemFontDirs() {
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if ext != ".ttf" && ext != ".otf" {
				return nil
			}
			name := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
			if !seen[strings.ToLower(name)] {
				seen[strings.ToLower(name)] = true
				names = append(names, name)
			}
			return nil
		})
	}
	sort.Strings(names)
	return names
}

func fontPathByName(name string) string {
	for _, dir := range systemFontDirs() {
		for _, ext := range []string{".ttf", ".otf", ".TTF", ".OTF"} {
			p := filepath.Join(dir, name+ext)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

func loadFontResource(path string) (fyne.Resource, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return fyne.NewStaticResource(filepath.Base(path), data), nil
}

func colorToHex(c color.Color) string {
	r, g, b, a := c.RGBA()
	return fmt.Sprintf("%02X%02X%02X%02X", uint8(r>>8), uint8(g>>8), uint8(b>>8), uint8(a>>8))
}

func hexToColor(s string) color.Color {
	if len(s) == 8 {
		if v, err := strconv.ParseUint(s, 16, 32); err == nil {
			return color.RGBA{R: uint8(v >> 24), G: uint8(v >> 16), B: uint8(v >> 8), A: uint8(v)}
		}
	}
	return color.RGBA{R: 0x00, G: 0x78, B: 0xD4, A: 0xFF}
}

// boldLabel returns a label rendered in bold — the standard section-header style.
func boldLabel(text string) *widget.Label {
	l := widget.NewLabel(text)
	l.TextStyle = fyne.TextStyle{Bold: true}
	return l
}

// prefSection stacks a bold header, a separator, and the section content —
// the visual building block of the Preferences tabs.
func prefSection(title string, content ...fyne.CanvasObject) *fyne.Container {
	objs := append([]fyne.CanvasObject{boldLabel(title), widget.NewSeparator()}, content...)
	return container.NewVBox(objs...)
}

// prefListMinHeight is the least a Preferences profile list can be dragged to:
// about two rows, so a list shrunk out of the way still shows that it is one.
const prefListMinHeight = 80

// showPreferencesDialog opens the tabbed preferences dialog: SCP & Network
// (local SCP identity, download folder, stall timeout, server profiles), User
// Interface (appearance, external viewer, tag highlights and profiles), and
// Modification & Export (de-identification profiles and defaults).
func showPreferencesDialog(a fyne.App, parent fyne.Window, current *appTheme, cfg *Settings, onApply func(Settings)) {
	if raiseOwnedWindow("preferences") {
		return
	}
	// w is the Preferences window itself, assigned as it opens at the foot of
	// this function. Everything built below — colour pickers, the server and
	// tag profile editors, confirmations, the modification-profile editor —
	// parents to w rather than to the window that opened Preferences: a child
	// parented to the latter would surface behind the blocked Preferences
	// window with no way to reach it. All such uses sit inside callbacks, so
	// the late assignment is in place long before any of them can run.
	var w fyne.Window
	themeLabel := "Light"
	if current.isDark {
		themeLabel = "Dark"
	}
	themeSelect := widget.NewRadioGroup([]string{"Light", "Dark"}, nil)
	themeSelect.SetSelected(themeLabel)

	// Colour theme pack selector. The Light/Dark radio applies only to packs
	// with variants; the fixed Catppuccin flavors disable it.
	packLabels := make([]string, len(themePackLabels))
	packByLabel := make(map[string]string, len(themePackLabels))
	currentPackLabel := themePackLabels[0].label
	for i, p := range themePackLabels {
		packLabels[i] = p.label
		packByLabel[p.label] = p.pack
		if p.pack == current.pack {
			currentPackLabel = p.label
		}
	}
	themePackSelect := widget.NewSelect(packLabels, func(label string) {
		if themePackHasVariants(packByLabel[label]) {
			themeSelect.Enable()
		} else {
			themeSelect.Disable()
		}
	})
	themePackSelect.SetSelected(currentPackLabel)

	fontSelect := widget.NewSelect([]string{"(default)", "(loading…)"}, nil)
	if current.fontName != "" {
		fontSelect.SetSelected(current.fontName)
	} else {
		fontSelect.SetSelected("(default)")
	}
	go func() {
		fonts := listSystemFonts()
		fyne.Do(func() {
			fontSelect.Options = append([]string{"(default)"}, fonts...)
			fontSelect.Refresh()
		})
	}()

	// Selected-row appearance controls (Phase 5-2E).
	chosenSelColor := hexToColor(cfg.SelectionColor) // empty/invalid → default blue
	selColorSwatch := canvas.NewRectangle(chosenSelColor)
	selColorSwatch.SetMinSize(fyne.NewSize(40, 20))
	selColorBtn := widget.NewButton("Choose colour…", func() {
		picker := dialog.NewColorPicker("Selection colour",
			"Colour applied to selected tree rows", func(c color.Color) {
				chosenSelColor = c
				selColorSwatch.FillColor = c
				selColorSwatch.Refresh()
			}, w)
		picker.Advanced = true
		picker.Show()
	})
	selBoldCheck := widget.NewCheck("Bold", nil)
	selBoldCheck.SetChecked(cfg.SelectionBold)
	selItalicCheck := widget.NewCheck("Italic", nil)
	selItalicCheck.SetChecked(cfg.SelectionItalic)

	appearanceSection := prefSection("Appearance",
		widget.NewForm(
			widget.NewFormItem("Colour theme", themePackSelect),
			widget.NewFormItem("Theme", themeSelect),
			widget.NewFormItem("Tree font", fontSelect),
			widget.NewFormItem("Selection colour", container.NewHBox(selColorSwatch, selColorBtn)),
			widget.NewFormItem("Selection style", container.NewHBox(selBoldCheck, selItalicCheck)),
		),
	)

	// Each profile list sits above a grip that drags it taller (resizegrip.go).
	// The height a drag leaves is window geometry, like the main window's
	// size, so it goes straight into cfg rather than waiting for Apply: it is
	// kept whichever way Preferences closes, and saved with the settings.
	listHeight := func(key string, def float32) float32 {
		if h := cfg.PrefListHeights[key]; h > 0 {
			return h
		}
		return def
	}
	resizableList := func(key string, scroll *container.Scroll, def float32) fyne.CanvasObject {
		return resizableHeight(scroll, listHeight(key, def), prefListMinHeight, func(h float32) {
			if cfg.PrefListHeights == nil {
				cfg.PrefListHeights = map[string]float32{}
			}
			cfg.PrefListHeights[key] = h
		})
	}

	// Server profiles list
	pendingProfiles := append([]ServerProfile(nil), cfg.Profiles...)
	profileList := container.NewVBox()
	// The local AE title a server profile's Test calls from: the Network
	// section's pending value, once that entry exists below.
	pendingLocalAE := func() string { return cfg.LocalAETitle }

	var buildProfileList func()
	buildProfileList = func() {
		rows := make([]fyne.CanvasObject, len(pendingProfiles))
		for i := range pendingProfiles {
			i := i
			nameLabel := widget.NewLabel(fmt.Sprintf("%s  (%s@%s:%d)", pendingProfiles[i].Name, pendingProfiles[i].RemoteAETitle, pendingProfiles[i].Host, pendingProfiles[i].Port))
			editBtn := widget.NewButton("Edit", func() {
				showServerProfileEditor(a, w, pendingProfiles[i], pendingLocalAE, func(updated ServerProfile) {
					pendingProfiles[i] = updated
					buildProfileList()
				})
			})
			deleteBtn := widget.NewButton("Delete", func() {
				pendingProfiles = append(pendingProfiles[:i], pendingProfiles[i+1:]...)
				buildProfileList()
			})
			// Up/Down reordering buttons (Phase 4-C).
			upBtn := widget.NewButtonWithIcon("", theme.MoveUpIcon(), func() {
				if i > 0 {
					pendingProfiles[i-1], pendingProfiles[i] = pendingProfiles[i], pendingProfiles[i-1]
					buildProfileList()
				}
			})
			downBtn := widget.NewButtonWithIcon("", theme.MoveDownIcon(), func() {
				if i < len(pendingProfiles)-1 {
					pendingProfiles[i], pendingProfiles[i+1] = pendingProfiles[i+1], pendingProfiles[i]
					buildProfileList()
				}
			})
			if i == 0 {
				upBtn.Disable()
			}
			if i == len(pendingProfiles)-1 {
				downBtn.Disable()
			}
			// nameLabel as center so it expands to fill available width; buttons pin right.
			rows[i] = container.NewBorder(nil, nil, nil,
				container.NewHBox(upBtn, downBtn, editBtn, deleteBtn), nameLabel)
		}
		profileList.Objects = rows
		profileList.Refresh()
	}
	buildProfileList()

	addProfileBtn := widget.NewButton("Add server…", func() {
		showServerProfileEditor(a, w, ServerProfile{Name: "New Server", Port: 104, InfoModel: "study"}, pendingLocalAE, func(added ServerProfile) {
			pendingProfiles = append(pendingProfiles, added)
			buildProfileList()
		})
	})

	serverSection := prefSection("Server Profiles",
		resizableList("servers", container.NewVScroll(profileList), 160), addProfileBtn)

	// Network — local SCP identity, download folder, stall watchdog
	localAEEntry := widget.NewEntry()
	localAEEntry.SetText(cfg.LocalAETitle)
	pendingLocalAE = func() string {
		if ae := strings.TrimSpace(localAEEntry.Text); ae != "" {
			return ae
		}
		return cfg.LocalAETitle
	}
	localPortEntry := widget.NewEntry()
	localPortEntry.SetText(fmt.Sprintf("%d", cfg.LocalSCPPort))

	downloadDirEntry := widget.NewEntry()
	downloadDirEntry.SetText(cfg.DownloadDir)
	downloadDirEntry.SetPlaceHolder("Select download folder…")
	dirBrowseBtn := widget.NewButton("Browse…", func() {
		start := strings.TrimSpace(downloadDirEntry.Text)
		go func() {
			dir, ok := browseFolder(w.Title(), "Choose the download folder", start)
			if !ok {
				return
			}
			fyne.Do(func() { downloadDirEntry.SetText(dir) })
		}()
	})

	stallEntry := widget.NewEntry()
	if cfg.RetrieveStallTimeoutSec != 0 {
		stallEntry.SetText(strconv.Itoa(cfg.RetrieveStallTimeoutSec))
	}
	stallEntry.SetPlaceHolder("120 (default)")
	stallItem := widget.NewFormItem("Retrieve stall timeout (s)", stallEntry)
	stallItem.HintText = "Abort a retrieve after this many seconds without data; negative disables"

	networkSection := prefSection("Network",
		widget.NewForm(
			widget.NewFormItem("Local AE Title", localAEEntry),
			widget.NewFormItem("Local SCP port", localPortEntry),
			widget.NewFormItem("Download folder",
				container.NewBorder(nil, nil, nil, dirBrowseBtn, downloadDirEntry)),
			stallItem,
		),
	)

	// Viewer section
	viewerPathEntry := widget.NewEntry()
	viewerPathEntry.SetText(cfg.ViewerPath)
	viewerPathEntry.SetPlaceHolder("Path to DICOM viewer executable…")
	viewerBrowseBtn := widget.NewButton("Browse…", func() {
		go func() {
			path, err := sqweekdialog.File().Filter("Executable", "exe").Load()
			if err != nil {
				return
			}
			fyne.Do(func() { viewerPathEntry.SetText(path) })
		}()
	})
	detectBtn := widget.NewButton("Auto-detect", func() {
		if p := DetectDefaultViewer(); p != "" {
			viewerPathEntry.SetText(p)
		} else {
			dialog.ShowInformation("Not found",
				"No known DICOM viewer was detected.\nInstall MicroDicom or RadiAnt, or browse to your viewer manually.", w)
		}
	})

	viewerSection := prefSection("Image Viewer",
		container.NewBorder(nil, nil,
			widget.NewLabel("External viewer"),
			container.NewHBox(viewerBrowseBtn, detectBtn),
			viewerPathEntry,
		),
	)

	// Tag Highlights section — private-tag italics and the malformed-VR colour
	// used by the View Tags window (ported from dicomhdr).
	italicCheck := widget.NewCheck("Italicize", nil)
	italicCheck.SetChecked(cfg.ItalicPrivate)

	chosenMalColor := malformedTagColor(cfg)
	malSwatch := canvas.NewRectangle(chosenMalColor)
	malSwatch.SetMinSize(fyne.NewSize(40, 20))
	malColorBtn := widget.NewButton("Choose colour…", func() {
		picker := dialog.NewColorPicker("Malformed tag colour",
			"Colour applied to tags whose VR violates the standard", func(c color.Color) {
				if c == nil {
					return
				}
				r, g, b, a := c.RGBA()
				chosenMalColor = color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: uint8(a >> 8)}
				malSwatch.FillColor = chosenMalColor
				malSwatch.Refresh()
			}, w)
		picker.Advanced = true
		picker.Show()
	})

	hlSection := prefSection("Tag Highlights",
		widget.NewForm(
			widget.NewFormItem("Private tags", italicCheck),
			widget.NewFormItem("Malformed tag", container.NewHBox(malSwatch, malColorBtn)),
		),
	)

	// Tag Profiles section — named tag sets coloured in the View Tags window.
	pendingTagProfiles := append([]TagProfile(nil), cfg.TagProfiles...)
	tagProfileList := container.NewVBox()

	var buildTagProfileList func()
	buildTagProfileList = func() {
		rows := make([]fyne.CanvasObject, len(pendingTagProfiles))
		for i := range pendingTagProfiles {
			i := i
			check := widget.NewCheck("", func(enabled bool) {
				pendingTagProfiles[i].Enabled = enabled
			})
			check.SetChecked(pendingTagProfiles[i].Enabled)
			desc := fmt.Sprintf("%s  (%d tags", pendingTagProfiles[i].Name, len(pendingTagProfiles[i].Tags))
			if m := pendingTagProfiles[i].Modalities; len(m) > 0 {
				desc += ", " + strings.Join(m, ", ") + " files only"
			}
			nameLabel := widget.NewLabel(desc + ")")
			editBtn := widget.NewButton("Edit", func() {
				showTagProfileEditor(a, w, pendingTagProfiles[i], func(updated TagProfile) {
					updated.Enabled = pendingTagProfiles[i].Enabled
					pendingTagProfiles[i] = updated
					buildTagProfileList()
				})
			})
			deleteBtn := widget.NewButton("Delete", func() {
				pendingTagProfiles = append(pendingTagProfiles[:i], pendingTagProfiles[i+1:]...)
				buildTagProfileList()
			})
			rows[i] = container.NewBorder(nil, nil,
				container.NewHBox(check, nameLabel),
				container.NewHBox(editBtn, deleteBtn),
			)
		}
		tagProfileList.Objects = rows
		tagProfileList.Refresh()
	}
	buildTagProfileList()

	addTagProfileBtn := widget.NewButton("Add profile…", func() {
		newP := TagProfile{
			Name:    "New Profile",
			Color:   color.RGBA{R: 0x00, G: 0x80, B: 0xFF, A: 0xFF},
			Enabled: true,
		}
		showTagProfileEditor(a, w, newP, func(added TagProfile) {
			pendingTagProfiles = append(pendingTagProfiles, added)
			buildTagProfileList()
		})
	})

	// The shipped Tag Profiles reach an install only on its first run; this
	// brings a later version's back (shippedprofiles.go), into the working copy.
	restoreTagProfilesBtn := widget.NewButton("Restore shipped profiles…", func() {
		showRestoreShippedFromPreferences(a, w, shippedTag, nil, pendingTagProfiles, func(chosen []shippedOffer) {
			pendingTagProfiles = restoreShippedTagProfiles(pendingTagProfiles,
				shippedOfferNames(chosen, shippedTag), shippedTagProfiles())
			buildTagProfileList()
		})
	})

	tpSection := prefSection("Tag Profiles",
		resizableList("tagProfiles", container.NewVScroll(tagProfileList), 120),
		container.NewGridWithColumns(2, addTagProfileBtn, restoreTagProfilesBtn))

	// Modification profiles — the de-identification recipes in
	// ~/.dicomqr/profiles.json. Edited as a working copy like the other lists
	// and committed only on Apply, and only when something actually changed —
	// the file is hand-editable and must never be rewritten gratuitously. If it
	// fails to parse, editing is disabled and Apply never overwrites it.
	var (
		loadedModProfiles  ModProfileConfig
		modProfilesLoadErr error
	)
	if profPath, perr := modifyProfilesPath(); perr != nil {
		modProfilesLoadErr = perr
	} else {
		loadedModProfiles, modProfilesLoadErr = loadModProfileConfig(profPath)
	}
	pendingModProfiles := maps.Clone(loadedModProfiles)
	if pendingModProfiles == nil {
		pendingModProfiles = ModProfileConfig{}
	}

	// The list's order, which the Modification menus follow too. It is kept
	// holding exactly the pending profiles: syncModOrder drops a deleted name
	// and appends a new one, while a rename keeps its place and a copy is
	// placed right after its source.
	pendingModOrder := orderedModProfileNames(pendingModProfiles, cfg.ModProfileOrder)
	syncModOrder := func() {
		pendingModOrder = orderedModProfileNames(pendingModProfiles, pendingModOrder)
	}

	modProfileList := container.NewVBox()
	var buildModProfileList func()
	buildModProfileList = func() {
		names := pendingModOrder
		rows := make([]fyne.CanvasObject, len(names))
		for i, n := range names {
			i, n := i, n
			p := pendingModProfiles[n]
			desc := fmt.Sprintf("%s  (%d set, %d remove", n, len(p.Sets), len(p.Removes))
			if len(p.PerModality) > 0 {
				desc += fmt.Sprintf(", %d per-modality", len(p.PerModality))
			}
			// Only a base conversion could not resolve survives loading; such a
			// profile will not run until it has been reviewed in the editor.
			if p.Base != "" {
				desc += ", needs review: base " + p.Base + " unresolved"
			}
			desc += ")"
			nameLabel := widget.NewLabel(desc)
			editBtn := widget.NewButton("Edit", func() {
				showModProfileEditor(a, w, n, pendingModProfiles[n], pendingModProfiles, cfg.DownloadDir,
					func(newName string, updated ModProfile) {
						if newName != n {
							delete(pendingModProfiles, n)
							if j := slices.Index(pendingModOrder, n); j >= 0 {
								pendingModOrder[j] = newName // a rename keeps its place
							}
						}
						pendingModProfiles[newName] = updated
						syncModOrder()
						buildModProfileList()
					})
			})
			// Profiles are self-contained, so a new one built from an existing
			// one starts as a full, independent copy rather than a reference to it.
			copyBtn := widget.NewButton("Copy", func() {
				showModProfileCopyEditor(a, w, n, pendingModProfiles[n], pendingModProfiles, cfg.DownloadDir,
					func(newName string, added ModProfile) {
						pendingModProfiles[newName] = added
						if j := slices.Index(pendingModOrder, n); j >= 0 {
							pendingModOrder = slices.Insert(pendingModOrder, j+1, newName)
						}
						syncModOrder()
						buildModProfileList()
					})
			})
			// Nothing refers to a profile by name any more, so deleting one can
			// break no other — and Cancel still undoes it until Apply.
			deleteBtn := widget.NewButton("Delete", func() {
				delete(pendingModProfiles, n)
				syncModOrder()
				buildModProfileList()
			})
			// Up/Down set the order the Modification menus list profiles in, as
			// the server list's set the Server dropdown's.
			upBtn := widget.NewButtonWithIcon("", theme.MoveUpIcon(), func() {
				if i > 0 {
					pendingModOrder[i-1], pendingModOrder[i] = pendingModOrder[i], pendingModOrder[i-1]
					buildModProfileList()
				}
			})
			downBtn := widget.NewButtonWithIcon("", theme.MoveDownIcon(), func() {
				if i < len(pendingModOrder)-1 {
					pendingModOrder[i], pendingModOrder[i+1] = pendingModOrder[i+1], pendingModOrder[i]
					buildModProfileList()
				}
			})
			if i == 0 {
				upBtn.Disable()
			}
			if i == len(names)-1 {
				downBtn.Disable()
			}
			rows[i] = container.NewBorder(nil, nil, nil,
				container.NewHBox(upBtn, downBtn, editBtn, copyBtn, deleteBtn), nameLabel)
		}
		modProfileList.Objects = rows
		modProfileList.Refresh()
	}

	addModProfileBtn := widget.NewButton("Add profile…", func() {
		showModProfileEditor(a, w, "", ModProfile{}, pendingModProfiles, cfg.DownloadDir,
			func(newName string, added ModProfile) {
				pendingModProfiles[newName] = added
				syncModOrder() // a new profile joins the end
				buildModProfileList()
			})
	})
	// As for Tag Profiles: a later version's shipped profiles, restored into
	// the working copy; one replaced is kept, renamed, below its replacement.
	restoreModProfilesBtn := widget.NewButton("Restore shipped profiles…", func() {
		showRestoreShippedFromPreferences(a, w, shippedModification, pendingModProfiles, nil, func(chosen []shippedOffer) {
			pendingModOrder, _ = restoreShippedModProfiles(pendingModProfiles, pendingModOrder,
				shippedOfferNames(chosen, shippedModification), shippedModProfiles())
			buildModProfileList()
		})
	})

	var modProfileSection fyne.CanvasObject
	if modProfilesLoadErr != nil {
		errLbl := widget.NewLabel(fmt.Sprintf(
			"profiles.json could not be read: %v\n\nFix or delete the file to enable profile editing. Apply will not overwrite it.",
			modProfilesLoadErr))
		errLbl.Wrapping = fyne.TextWrapWord
		modProfileSection = prefSection("Modification Profiles", errLbl)
	} else {
		buildModProfileList()
		modProfileSection = prefSection("Modification Profiles",
			resizableList("modProfiles", container.NewVScroll(modProfileList), 140),
			container.NewGridWithColumns(2, addModProfileBtn, restoreModProfilesBtn))
	}

	// Modification/export defaults
	modOutDirEntry := widget.NewEntry()
	modOutDirEntry.SetText(cfg.ModifyOutputDir)
	modOutDirEntry.SetPlaceHolder("No default — the first folder chosen in the Modification dialog is saved here")
	modOutBrowseBtn := widget.NewButton("Browse…", func() {
		start := strings.TrimSpace(modOutDirEntry.Text)
		go func() {
			dir, ok := browseFolder(w.Title(), "Choose default output folder for modified files", start)
			if !ok {
				return
			}
			fyne.Do(func() { modOutDirEntry.SetText(dir) })
		}()
	})
	modOutItem := widget.NewFormItem("Default output folder",
		container.NewBorder(nil, nil, nil, modOutBrowseBtn, modOutDirEntry))
	modOutItem.HintText = "Used directly by the Modification dialog (no picker on routine runs); must be outside the download folder"

	exportFormatSelect := widget.NewSelect([]string{"CSV", "JSON"}, nil)
	if strings.EqualFold(cfg.ExportFormat, "json") {
		exportFormatSelect.SetSelected("JSON")
	} else {
		exportFormatSelect.SetSelected("CSV")
	}

	exportFmtItem := widget.NewFormItem("Default export format", exportFormatSelect)
	exportFmtItem.HintText = "File type listed first in the View Tags Export Tags… save dialog"

	defaultsSection := prefSection("Defaults",
		widget.NewForm(
			modOutItem,
			exportFmtItem,
		),
	)

	// NIfTI conversion: its own output folder (user decision 2026-12-10), kept
	// apart from the de-identified exports, and whether files are compressed.
	niftiOutDirEntry := widget.NewEntry()
	niftiOutDirEntry.SetText(cfg.NiftiOutputDir)
	niftiOutDirEntry.SetPlaceHolder("No default — the first folder chosen in the Convert to NIfTI window is saved here")
	niftiOutBrowseBtn := widget.NewButton("Browse…", func() {
		start := strings.TrimSpace(niftiOutDirEntry.Text)
		go func() {
			dir, ok := browseFolder(w.Title(), "Choose default output folder for NIfTI files", start)
			if !ok {
				return
			}
			fyne.Do(func() { niftiOutDirEntry.SetText(dir) })
		}()
	})
	niftiOutItem := widget.NewFormItem("Output folder",
		container.NewBorder(nil, nil, nil, niftiOutBrowseBtn, niftiOutDirEntry))
	niftiOutItem.HintText = "Used directly by Convert to NIfTI (no picker on routine runs); must be outside the download folder"
	niftiGzCheck := widget.NewCheck("Compress (.nii.gz)", nil)
	niftiGzCheck.SetChecked(!cfg.NiftiUncompressed)
	niftiGzItem := widget.NewFormItem("Compression", niftiGzCheck)
	niftiGzItem.HintText = "The default; the Convert to NIfTI window can choose either for one run"
	niftiSidecarCheck := widget.NewCheck("Write a JSON sidecar (.json) beside each file", nil)
	niftiSidecarCheck.SetChecked(!cfg.NiftiNoSidecar)
	niftiSidecarItem := widget.NewFormItem("Sidecar", niftiSidecarCheck)
	niftiSidecarItem.HintText = "Acquisition details, never names, IDs, dates or UIDs; the window can choose for one run"
	niftiSection := prefSection("NIfTI Conversion", widget.NewForm(niftiOutItem, niftiGzItem, niftiSidecarItem))

	cancelBtn := widget.NewButton("Cancel", func() { w.Close() })
	applyBtn := widget.NewButton("Apply", func() {
		current.isDark = themeSelect.Selected == "Dark"
		current.pack = packByLabel[themePackSelect.Selected]
		current.base = themePackBase(current.pack)
		if fontSelect.Selected == "(default)" {
			current.font = nil
			current.fontName = ""
		} else {
			if path := fontPathByName(fontSelect.Selected); path != "" {
				if res, err := loadFontResource(path); err == nil {
					current.font = res
					current.fontName = fontSelect.Selected
				}
			}
		}

		port := cfg.LocalSCPPort
		if p, err := strconv.Atoi(localPortEntry.Text); err == nil && p > 0 && p < 65536 {
			port = p
		}
		stall := cfg.RetrieveStallTimeoutSec
		if s := strings.TrimSpace(stallEntry.Text); s == "" {
			stall = 0 // blank = use the built-in default (120 s)
		} else if v, err := strconv.Atoi(s); err == nil {
			stall = v
		}

		// Copy-then-overwrite: fields without dialog controls (window size,
		// anything added later) carry through instead of being silently zeroed.
		updated := *cfg
		updated.DarkTheme = current.isDark
		updated.UITheme = current.pack
		updated.FontName = current.fontName
		updated.LocalAETitle = localAEEntry.Text
		updated.LocalSCPPort = port
		updated.DownloadDir = downloadDirEntry.Text
		updated.Profiles = pendingProfiles
		updated.SelectionColor = colorToHex(chosenSelColor)
		updated.SelectionBold = selBoldCheck.Checked
		updated.SelectionItalic = selItalicCheck.Checked
		updated.ViewerPath = viewerPathEntry.Text
		updated.ItalicPrivate = italicCheck.Checked
		updated.MalformedColor = colorToHex(chosenMalColor)
		updated.TagProfiles = pendingTagProfiles
		updated.RetrieveStallTimeoutSec = stall
		updated.ModifyOutputDir = strings.TrimSpace(modOutDirEntry.Text)
		updated.NiftiOutputDir = strings.TrimSpace(niftiOutDirEntry.Text)
		updated.NiftiUncompressed = !niftiGzCheck.Checked
		updated.NiftiNoSidecar = !niftiSidecarCheck.Checked
		// Only from a store that loaded: with profiles.json unreadable the list
		// is empty, and saving that would throw the user's order away.
		if modProfilesLoadErr == nil {
			updated.ModProfileOrder = storedModProfileOrder(pendingModOrder)
		}
		if exportFormatSelect.Selected == "JSON" {
			updated.ExportFormat = "json"
		} else {
			updated.ExportFormat = "csv"
		}

		if updated.ModifyOutputDir != "" && pathWithinDir(updated.ModifyOutputDir, updated.DownloadDir) {
			dialog.ShowError(fmt.Errorf(
				"the default modification output folder must be outside the download folder (%s) — modified files are never mixed into the local index",
				updated.DownloadDir), w)
			return
		}
		if updated.NiftiOutputDir != "" && pathWithinDir(updated.NiftiOutputDir, updated.DownloadDir) {
			dialog.ShowError(fmt.Errorf(
				"the NIfTI output folder must be outside the download folder (%s), which holds DICOM files only",
				updated.DownloadDir), w)
			return
		}

		// Commit modification-profile edits. Nothing else holds the working
		// copy, so a failed save means the edits are gone once the dialog
		// closes — say so.
		if modProfilesLoadErr == nil && !reflect.DeepEqual(pendingModProfiles, loadedModProfiles) {
			profPath, perr := modifyProfilesPath()
			if perr == nil {
				perr = saveModProfileConfig(profPath, pendingModProfiles)
			}
			if perr != nil {
				dialog.ShowError(fmt.Errorf(
					"Modification profile changes could not be saved to disk and will be lost:\n\n%v", perr), w)
			}
		}

		if err := saveSettingsE(updated); err != nil {
			// Apply for this session regardless, but make the persistence
			// failure impossible to miss — losing a mid-session preference
			// change silently is how misconfigurations go unnoticed.
			dialog.ShowError(fmt.Errorf(
				"Settings were applied for this session but could not be saved to disk:\n\n%v", err), w)
		}
		a.Settings().SetTheme(current)
		onApply(updated)
		refreshOpenTagViewers()
		w.Close()
	})

	buttonRow := container.NewBorder(
		widget.NewSeparator(), nil, nil, nil,
		container.NewPadded(container.NewBorder(nil, nil, nil, container.NewHBox(cancelBtn, applyBtn))),
	)

	// Three tabs, each scrolling independently; the button row stays pinned
	// below the tab container so Cancel/Apply are always visible. Each tab's
	// content is padded clear of its scrollbar (padForScrollbar) because the
	// profile lists inside these tabs scroll on their own — without the
	// gutter, the list's scrollbar and the tab's sit in each other's grab
	// zones. The whole tab is padded rather than just the lists, so the tab
	// keeps one right edge and anything scrollable added later is covered.
	tabs := container.NewAppTabs(
		container.NewTabItem("SCP & Network",
			container.NewVScroll(padForScrollbar(container.NewVBox(networkSection, serverSection)))),
		container.NewTabItem("User Interface",
			container.NewVScroll(padForScrollbar(container.NewVBox(appearanceSection, viewerSection, hlSection, tpSection)))),
		container.NewTabItem("Modification & Export",
			container.NewVScroll(padForScrollbar(container.NewVBox(modProfileSection, defaultsSection, niftiSection)))),
	)

	minSize := canvas.NewRectangle(color.Transparent)
	minSize.SetMinSize(fyne.NewSize(640, 520))
	content := container.NewStack(minSize,
		container.NewBorder(nil, buttonRow, nil, nil, tabs))
	// Preferences owns the modification-profile editors it opens, so closing
	// it takes them with it; blocking the window behind it preserves what the
	// dialog gave for free, and matters because Apply writes a whole settings
	// snapshot back — letting the main window be changed underneath would
	// silently discard those changes.
	openOwnedWindow(a, windowSpec{
		Key:      "preferences",
		Title:    "Preferences",
		Size:     fyne.NewSize(720, 640),
		Place:    "preferences",
		Parent:   parent,
		Blocking: true,
	}, func(win fyne.Window) fyne.CanvasObject {
		w = win
		return content
	})
}

// showServerProfileEditor opens an editor window for a single ServerProfile,
// owned by and blocking parent (the Preferences window). localAE supplies the
// local AE title the Test button calls from — Preferences' pending value, so
// an AE title edited but not yet applied is the one tested.
func showServerProfileEditor(a fyne.App, parent fyne.Window, p ServerProfile, localAE func() string,
	onSave func(ServerProfile)) {
	nameEntry := widget.NewEntry()
	nameEntry.SetText(p.Name)

	aeEntry := widget.NewEntry()
	aeEntry.SetText(p.RemoteAETitle)
	aeEntry.Validator = func(s string) error {
		s = strings.TrimSpace(s)
		if s == "" {
			return fmt.Errorf("AE title is required")
		}
		if len(s) > 16 {
			return fmt.Errorf("AE title must be ≤ 16 characters")
		}
		return nil
	}

	hostEntry := widget.NewEntry()
	hostEntry.SetText(p.Host)

	portEntry := widget.NewEntry()
	portEntry.SetText(fmt.Sprintf("%d", p.Port))
	portEntry.Validator = func(s string) error {
		v, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || v < 1 || v > 65535 {
			return fmt.Errorf("port must be 1–65535")
		}
		return nil
	}

	timeoutEntry := widget.NewEntry()
	if p.ConnectTimeout > 0 {
		timeoutEntry.SetText(fmt.Sprintf("%d", p.ConnectTimeout))
	}
	timeoutEntry.SetPlaceHolder("10 (default)")

	modelSelect := widget.NewSelect([]string{"study", "patient", "patient-study-only"}, nil)
	modelSelect.SetSelected(p.InfoModel)

	retrieveMethodSelect := widget.NewSelect([]string{"C-MOVE (default)", "C-GET", "Auto"}, nil)
	switch p.RetrieveMethod {
	case "GET":
		retrieveMethodSelect.SetSelected("C-GET")
	case "AUTO":
		retrieveMethodSelect.SetSelected("Auto")
	default:
		retrieveMethodSelect.SetSelected("C-MOVE (default)")
	}

	// Requiring a syntax guarantees every retrieved file is in it on disk:
	// the server sends it directly, or the file is converted on receipt from
	// a decodable syntax; otherwise the retrieve fails with an error.
	const (
		tsLabelAny      = "As stored (server decides)"
		tsLabelExplicit = "Explicit VR LE (uncompressed — convert locally if needed)"
		tsLabelImplicit = "Implicit VR LE (uncompressed — convert locally if needed)"
	)
	tsSelect := widget.NewSelect([]string{tsLabelAny, tsLabelExplicit, tsLabelImplicit}, nil)
	switch p.TransferSyntax {
	case tsPrefExplicitLE:
		tsSelect.SetSelected(tsLabelExplicit)
	case tsPrefImplicitLE:
		tsSelect.SetSelected(tsLabelImplicit)
	default:
		tsSelect.SetSelected(tsLabelAny)
	}

	parallelEntry := widget.NewEntry()
	if p.ParallelTransfers > 1 {
		parallelEntry.SetText(strconv.Itoa(p.ParallelTransfers))
	}
	parallelEntry.SetPlaceHolder("1 (default)")
	parallelEntry.Validator = func(s string) error {
		if strings.TrimSpace(s) == "" {
			return nil
		}
		v, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || v < 1 || v > maxParallelTransfers {
			return fmt.Errorf("parallel transfers must be 1–%d", maxParallelTransfers)
		}
		return nil
	}
	parallelValue := func() int {
		v, err := strconv.Atoi(strings.TrimSpace(parallelEntry.Text))
		if err != nil {
			return 1
		}
		return min(max(v, 1), maxParallelTransfers)
	}

	// The form as edited so far, for Save and for Test. Starting from p keeps
	// every field this window does not edit — a fresh struct literal here
	// once would have silently zeroed any field added later.
	edited := func() ServerProfile {
		out := p
		out.Name = nameEntry.Text
		out.RemoteAETitle = strings.ToUpper(strings.TrimSpace(aeEntry.Text))
		out.Host = strings.TrimSpace(hostEntry.Text)
		if v, err := strconv.Atoi(strings.TrimSpace(portEntry.Text)); err == nil && v > 0 && v < 65536 {
			out.Port = v
		}
		out.ConnectTimeout = 0
		if v, err := strconv.Atoi(strings.TrimSpace(timeoutEntry.Text)); err == nil && v > 0 {
			out.ConnectTimeout = v
		}
		out.InfoModel = modelSelect.Selected
		out.RetrieveMethod = "MOVE"
		switch retrieveMethodSelect.Selected {
		case "C-GET":
			out.RetrieveMethod = "GET"
		case "Auto":
			out.RetrieveMethod = "AUTO"
		}
		out.TransferSyntax = tsPrefAny
		switch tsSelect.Selected {
		case tsLabelExplicit:
			out.TransferSyntax = tsPrefExplicitLE
		case tsLabelImplicit:
			out.TransferSyntax = tsPrefImplicitLE
		}
		out.ParallelTransfers = 0 // omitted from settings.json when one
		if v := parallelValue(); v > 1 {
			out.ParallelTransfers = v
		}
		return out
	}

	var win fyne.Window // assigned in openOwnedWindow's build callback

	// Test opens the entered number of associations at once with C-ECHO — the
	// one thing that can be checked without retrieving anything.
	testResult := widget.NewLabel("")
	testResult.Wrapping = fyne.TextWrapWord
	var testBtn *widget.Button
	testBtn = widget.NewButton("Test", func() {
		if err := aeEntry.Validate(); err != nil {
			dialog.ShowError(err, win)
			return
		}
		if err := portEntry.Validate(); err != nil {
			dialog.ShowError(err, win)
			return
		}
		if err := parallelEntry.Validate(); err != nil {
			dialog.ShowError(err, win)
			return
		}
		prof := edited()
		n := parallelValue()
		connect := 10 * time.Second
		if prof.ConnectTimeout > 0 {
			connect = time.Duration(prof.ConnectTimeout) * time.Second
		}
		testBtn.Disable()
		testResult.SetText(fmt.Sprintf("Opening %d connection(s) to %s at once…", n, prof.RemoteAETitle))
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), connect+5*time.Second)
			defer cancel()
			errs := NewDicomClient(prof, localAE()).EchoConcurrent(ctx, n)
			text := describeConcurrentEcho(errs)
			logInfo("server profile test: %s@%s:%d, %d at once — %s", prof.RemoteAETitle, prof.Host, prof.Port, n,
				strings.ReplaceAll(text, "\n", "; "))
			fyne.Do(func() {
				testResult.SetText(text)
				testBtn.Enable()
			})
		}()
	})

	parallelNote := widget.NewLabel(fmt.Sprintf(
		"How many studies or series to retrieve at once, each on its own connection (1–%d). "+
			"More than one helps only if the server allows several connections from this AE at once; "+
			"if it refuses, the retrieve carries on one at a time. "+
			"Test opens that many connections together — it shows the server accepts them, "+
			"not that retrieves get faster: some servers send C-MOVE deliveries one at a time regardless.",
		maxParallelTransfers))
	parallelNote.Wrapping = fyne.TextWrapWord
	parallelNote.TextStyle = fyne.TextStyle{Italic: true}

	parallelItem := widget.NewFormItem("Parallel transfers", container.NewBorder(nil, nil, nil, testBtn, parallelEntry))
	parallelItem.HintText = "Connections opened at once — for retrieves and pushes alike"
	form := widget.NewForm(
		widget.NewFormItem("Profile name", nameEntry),
		widget.NewFormItem("Remote AE Title", aeEntry),
		widget.NewFormItem("Host", hostEntry),
		widget.NewFormItem("Port", portEntry),
		widget.NewFormItem("Connect timeout (s)", timeoutEntry),
		widget.NewFormItem("Info model", modelSelect),
		widget.NewFormItem("Retrieve method", retrieveMethodSelect),
		widget.NewFormItem("Transfer syntax", tsSelect),
		parallelItem,
	)

	// The window stays open until the profile validates, so a validation
	// failure never throws away the edits — which a confirm dialog, hiding
	// before its callback runs, used to.
	cancelBtn := widget.NewButton("Cancel", func() { win.Close() })
	saveBtn := widget.NewButton("Save", func() {
		// Inline validation (Phase 3-I): show error and abort if invalid.
		for _, e := range []*widget.Entry{aeEntry, portEntry, parallelEntry} {
			if err := e.Validate(); err != nil {
				dialog.ShowError(err, win)
				return
			}
		}
		win.Close()
		onSave(edited())
	})
	saveBtn.Importance = widget.HighImportance
	buttonRow := container.NewBorder(
		widget.NewSeparator(), nil, nil, nil,
		container.New(
			layout.NewCustomPaddedLayout(modEditorMargin, modEditorMargin, modEditorMargin, modEditorMargin),
			container.NewHBox(layout.NewSpacer(), cancelBtn, saveBtn)),
	)

	body := container.NewVScroll(container.New(
		layout.NewCustomPaddedLayout(modEditorMargin, modEditorMargin, modEditorMargin, modEditorMargin),
		container.NewVBox(form, parallelNote, testResult)))
	body.SetMinSize(fyne.NewSize(0, 240))
	// Wide enough that the transfer syntax options ("Explicit VR LE
	// (uncompressed — convert locally if needed)") read in full.
	minWidth := canvas.NewRectangle(color.Transparent)
	minWidth.SetMinSize(fyne.NewSize(600, 0))

	title := "Edit Server"
	if p.Name != "" {
		title = "Edit Server — " + p.Name
	}
	// Owned by the Preferences window, which it blocks: Save writes into
	// Preferences' pending profile list, so that list must not change
	// underneath, and closing Preferences takes this window with it.
	// Unkeyed: blocking already makes a second one unreachable.
	openOwnedWindow(a, windowSpec{
		Title:    title,
		Size:     fyne.NewSize(660, 620),
		Place:    "server-editor",
		Parent:   parent,
		Blocking: true,
	}, func(w fyne.Window) fyne.CanvasObject {
		win = w
		return container.NewStack(minWidth, container.NewBorder(nil, buttonRow, nil, nil, body))
	})
}

// describeConcurrentEcho reports a Test of n connections at once: a headline,
// then one line per connection, naming a refusal's reason.
func describeConcurrentEcho(errs []error) string {
	ok := 0
	var lines []string
	for i, err := range errs {
		var rj *netdicom.AssociationRejectedError
		switch {
		case err == nil:
			ok++
			lines = append(lines, fmt.Sprintf("#%d: OK", i+1))
		case errors.As(err, &rj):
			lines = append(lines, fmt.Sprintf("#%d: refused — %s", i+1, rj.ReasonText()))
		default:
			lines = append(lines, fmt.Sprintf("#%d: failed — %v", i+1, err))
		}
	}
	head := fmt.Sprintf("The server accepted %d of %d connections at once.", ok, len(errs))
	switch {
	case len(errs) == 1 && ok == 1:
		head = "The server accepted the connection."
	case ok == len(errs):
		head = fmt.Sprintf("The server accepted all %d connections at once.", ok)
	case ok > 1:
		head += fmt.Sprintf(" Parallel transfers above %d will fall back to one at a time.", ok)
	case ok == 1:
		head += " Leave Parallel transfers at 1 for this server."
	}
	return head + "\n" + strings.Join(lines, "\n")
}
