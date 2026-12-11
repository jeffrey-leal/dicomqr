package main

import (
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// newFilterBar is the bar above a results tree: the Filter results… box and
// the Expand All, Collapse All and Clear buttons. Query Results, Local Browse
// and Import each put one over their own tree.
//
// The filter decides what the tree holds, not only what it draws: hidden
// studies leave childUIDs, which is what selecting, retrieving, pushing and
// deleting a patient all expand through. Every change therefore prunes the
// selection as well, so nothing hidden stays selected and no patient row stands
// for studies that are not on screen.
func newFilterBar(model *resultsModel, sel *nodeSelection, tree *widget.Tree) fyne.CanvasObject {
	apply := func(text string) {
		model.setFilter(text)
		sel.Prune()
		if model.filter != "" {
			tree.OpenAllBranches()
		}
		tree.Refresh()
	}

	entry := widget.NewEntry()
	entry.SetPlaceHolder("Filter results…")
	var debounce *time.Timer
	entry.OnChanged = func(s string) {
		if debounce != nil {
			debounce.Stop()
		}
		debounce = time.AfterFunc(150*time.Millisecond, func() {
			fyne.Do(func() { apply(s) })
		})
	}

	return container.NewBorder(nil, nil, nil,
		container.NewHBox(
			widget.NewButton("Expand All", func() { tree.OpenAllBranches() }),
			widget.NewButton("Collapse All", func() { collapseAllTree(tree) }),
			widget.NewButton("Clear", func() {
				entry.SetText("")
				apply("")
			}),
		),
		entry,
	)
}

// How far a matching row's background moves from the theme's background toward
// its warning colour: enough to find by eye while scrolling, little enough that
// the row's text stays readable. A dark background takes a smaller step, since
// the warning colour is light and eats the text's contrast faster there.
const (
	matchTintLight = 0.35
	matchTintDark  = 0.15
)

// matchTint is the background of a row that matches the filter or the series
// description searched for. A background rather than a text style, because the
// selection already owns the text's colour and weight and a row can be both.
func matchTint() color.Color {
	return matchTintColor(theme.Color(theme.ColorNameBackground), theme.Color(theme.ColorNameWarning))
}

// matchTintColor is matchTint for a theme's background and warning colours.
func matchTintColor(bg, warning color.Color) color.Color {
	step := matchTintLight
	if relativeLuminance(bg) < 0.5 {
		step = matchTintDark
	}
	return mixColor(bg, warning, step)
}
