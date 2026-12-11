package main

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

// filterTestModel is two patients: DOE with three studies, of which one holds
// an MPRAGE series and one is called MPRAGE itself, and SMITH with one study.
func filterTestModel() *resultsModel {
	m := newResultsModel()
	m.addStudy("DOE^JANE", "P1", "S1", "20240101", "MR BRAIN", "", "MR")
	m.addSeries("S1", "R1a", "MR", "1", "Localizer", 3)
	m.addSeries("S1", "R1b", "MR", "2", "Sag T1 MPRAGE", 176)
	m.addStudy("DOE^JANE", "P1", "S2", "20240201", "CT CHEST", "", "CT")
	m.addSeries("S2", "R2a", "CT", "1", "Lung 1mm", 400)
	m.addStudy("DOE^JANE", "P1", "S3", "20240301", "Research mprage protocol", "", "MR")
	m.addSeries("S3", "R3a", "MR", "1", "Resting state", 200)
	m.addStudy("SMITH^ANN", "P2", "S4", "20240401", "CT ABDOMEN", "", "CT")
	m.addSeries("S4", "R4a", "CT", "1", "Axial", 100)
	return m
}

// The filter picks studies, not whole patients: one whose series match, or
// whose own row does, and every series of it.
func TestFilterShowsMatchingStudies(t *testing.T) {
	m := filterTestModel()
	m.setFilter("  mprage ")
	if got, want := m.childUIDs(""), []string{"P:P1"}; !slices.Equal(got, want) {
		t.Errorf("patients shown %v, want %v", got, want)
	}
	if got, want := m.childUIDs("P:P1"), []string{"S:S1", "S:S3"}; !slices.Equal(got, want) {
		t.Errorf("studies shown %v, want %v", got, want)
	}
	if got, want := m.childUIDs("S:S1"), []string{"R:R1a", "R:R1b"}; !slices.Equal(got, want) {
		t.Errorf("series shown %v, want %v — a shown study keeps all of its series", got, want)
	}
	if got, want := m.hiddenNote("P:P1"), "  (2 of 3 studies shown)"; got != want {
		t.Errorf("note %q, want %q", got, want)
	}

	// Only the rows that match are marked.
	for id, want := range map[string]bool{
		"P:P1": false, "S:S1": false, "R:R1a": false, "R:R1b": true, "S:S3": true, "R:R3a": false,
	} {
		if got := m.highlighted(id); got != want {
			t.Errorf("highlighted(%s) = %v, want %v", id, got, want)
		}
	}
	for id, want := range map[string]bool{
		"P:P1": true, "P:P2": false, "S:S1": true, "S:S2": false, "R:R1a": true, "R:R2a": false, "S:gone": false,
	} {
		if got := m.shown(id); got != want {
			t.Errorf("shown(%s) = %v, want %v", id, got, want)
		}
	}

	// A patient whose own row matches keeps every study.
	m.setFilter("doe^jane")
	if got, want := m.childUIDs("P:P1"), []string{"S:S1", "S:S2", "S:S3"}; !slices.Equal(got, want) {
		t.Errorf("studies of a matching patient %v, want %v", got, want)
	}
	if got := m.hiddenNote("P:P1"); got != "" {
		t.Errorf("note %q with nothing hidden", got)
	}

	m.setFilter("")
	if got := len(m.childUIDs("")) + len(m.childUIDs("P:P1")); got != 5 {
		t.Errorf("%d rows after clearing the filter, want 2 patients and 3 studies", got)
	}
	if m.highlighted("R:R1b") {
		t.Error("a row is still marked after clearing the filter")
	}
}

var filterTestFiles = map[string][]string{
	"R1a": {"1a"}, "R1b": {"1b"}, "R2a": {"2a"}, "R3a": {"3a"}, "R4a": {"4a"},
}

func selectedFiles(sel *nodeSelection) string {
	paths := sel.Paths(filterTestFiles)
	sort.Strings(paths)
	return strings.Join(paths, " ")
}

// A patient selected while the filter hides some of its studies must never
// come to stand for the hidden ones — not while filtered, and not when the
// filter is cleared with the patient still selected. What Paths returns is
// what Push, Modify and Delete act on.
func TestFilteredPatientSelectionNeverReachesHiddenStudies(t *testing.T) {
	m := filterTestModel()
	sel := newTestSelection(m)
	filter := func(s string) { m.setFilter(s); sel.Prune() } // as newFilterBar does

	filter("mprage")
	sel.Click("P:P1", 0)
	if got := selectedFiles(sel); got != "1a 1b 3a" {
		t.Errorf("filtered patient covers %q, want the two studies shown", got)
	}
	expectSelected(t, sel, []string{"P:P1", "S:S1", "S:S3"}, []string{"S:S2"})

	filter("")
	if got := selectedFiles(sel); got != "1a 1b 3a" {
		t.Errorf("after clearing the filter the selection covers %q, want what was selected", got)
	}
	expectSelected(t, sel, []string{"S:S1", "S:S3"}, []string{"P:P1", "S:S2"})

	// Right-clicking the patient goes by the tree too, selection or not.
	filter("mprage")
	if got := len(filesForNode("P:P1", m, filterTestFiles)); got != 3 {
		t.Errorf("the filtered patient's own files: %d, want 3", got)
	}
}

// What the filter hides is deselected, so nothing off screen is acted on, and
// Select All takes only what is shown.
func TestFilterDeselectsWhatItHides(t *testing.T) {
	m := filterTestModel()
	sel := newTestSelection(m)
	sel.SelectAll(m.activeRoots())
	if got := selectedFiles(sel); got != "1a 1b 2a 3a 4a" {
		t.Fatalf("select all covers %q", got)
	}
	m.setFilter("lung")
	sel.Prune()
	if got := selectedFiles(sel); got != "2a" {
		t.Errorf("after filtering the selection covers %q, want only the study shown", got)
	}
	m.setFilter("")
	sel.Prune()
	expectSelected(t, sel, []string{"S:S2", "R:R2a"}, []string{"P:P1", "S:S1", "P:P2"})

	m.setFilter("axial")
	sel.Prune()
	sel.SelectAll(m.activeRoots())
	if got := selectedFiles(sel); got != "4a" {
		t.Errorf("select all under a filter covers %q, want 4a", got)
	}
}

// A reload that brings a new study under a selected patient, filter or none,
// leaves the patient's flag off rather than silently covering the newcomer.
func TestPruneDropsBranchFlagOverUnselectedRow(t *testing.T) {
	m := filterTestModel()
	sel := newTestSelection(m)
	sel.Click("P:P2", 0)
	m.addStudy("SMITH^ANN", "P2", "S5", "20240501", "CT HEAD", "", "CT")
	m.addSeries("S5", "R5a", "CT", "1", "Axial", 10)
	sel.Prune()
	expectSelected(t, sel, []string{"S:S4", "R:R4a"}, []string{"P:P2", "S:S5", "R:R5a"})

	// And a new series under a selected study takes both flags off.
	sel.Clear()
	sel.Click("S:S4", 0)
	m.addSeries("S4", "R4b", "CT", "2", "Coronal", 10)
	sel.Prune()
	expectSelected(t, sel, []string{"R:R4a"}, []string{"S:S4", "R:R4b"})
}

// A row shows the tint only while it matches, whatever its selection.
func TestQueryRowMarksMatches(t *testing.T) {
	test.NewTempApp(t)
	m := filterTestModel()
	sel := newTestSelection(m)
	cfg := &Settings{}
	row := newQueryRow(nil, nil)

	row.show("R:R1b", m, sel, cfg)
	if row.tint.Visible() {
		t.Error("row tinted with no filter")
	}
	m.setFilter("mprage")
	sel.Click("R:R1b", 0)
	row.show("R:R1b", m, sel, cfg)
	if !row.tint.Visible() || row.tint.FillColor == canvas.NewRectangle(nil).FillColor {
		t.Error("matching row not tinted")
	}
	if row.ct.Color != theme.Color(theme.ColorNamePrimary) {
		t.Error("a selected matching row lost the selection's colour")
	}
	// The same row object reused for another node, as the tree does.
	row.show("R:R1a", m, sel, cfg)
	if row.tint.Visible() {
		t.Error("row not matching the filter is tinted")
	}
	row.show("P:P1", m, sel, cfg)
	if !strings.HasSuffix(row.ct.Text, "(2 of 3 studies shown)") {
		t.Errorf("patient row %q does not say studies are hidden", row.ct.Text)
	}
}

// In every theme the tint can be told from the background, and text on it
// stays readable: at least 4.5:1 for an ordinary row (WCAG AA). The
// selection's default colour, drawn bold, starts as low as 3.6:1 on a plain
// background, so it is held to 2.75:1.
func TestMatchTintInEveryTheme(t *testing.T) {
	for _, p := range themePackLabels {
		variants := []bool{false}
		if themePackHasVariants(p.pack) {
			variants = []bool{false, true}
		}
		for _, dark := range variants {
			th := newAppTheme(dark, p.pack)
			bg := th.Color(theme.ColorNameBackground, theme.VariantLight)
			fg := th.Color(theme.ColorNameForeground, theme.VariantLight)
			primary := th.Color(theme.ColorNamePrimary, theme.VariantLight)
			tint := matchTintColor(bg, th.Color(theme.ColorNameWarning, theme.VariantLight))
			onBg, text := contrastRatio(tint, bg), contrastRatio(fg, tint)
			sel, selBg := contrastRatio(primary, tint), contrastRatio(primary, bg)
			t.Logf("%-28s dark=%-5v tint %v: %.2f:1 on background, text %.2f:1, selected %.2f:1 (was %.2f:1)",
				p.label, dark, tint, onBg, text, sel, selBg)
			if onBg < 1.2 {
				t.Errorf("%s dark=%v: tint %v on background is %.2f:1, want >= 1.2", p.label, dark, tint, onBg)
			}
			if text < 4.5 {
				t.Errorf("%s dark=%v: text on tint %v is %.2f:1, want >= 4.5", p.label, dark, tint, text)
			}
			if sel < 2.75 {
				t.Errorf("%s dark=%v: selected text on tint is %.2f:1, from %.2f:1", p.label, dark, sel, selBg)
			}
		}
	}
}
