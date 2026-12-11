package main

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// queryRow is the canvas object used for each row in the results tree.
// Mirrors treeRow from dicomhdr: tap to select, right-click context menu.
// Also implements desktop.Mouseable, solely to read the Ctrl/Shift modifiers
// that decide what a click does to the selection (nodeSelection.Click) —
// fyne.PointEvent (what Tapped receives) carries none. Fyne's driver calls
// MouseUp immediately before Tapped for the same click (and Tapped only ever
// fires after a primary-button release), so capturing the modifiers in
// MouseUp and consuming them in Tapped needs no state that survives across
// separate clicks.
type queryRow struct {
	widget.BaseWidget
	tint     *canvas.Rectangle // behind the text, visible on a matching row
	ct       *canvas.Text
	nodeID   string
	onTapped func(id string, mods fyne.KeyModifier)
	onMenu   func(id string, pos fyne.Position)
	mods     fyne.KeyModifier
}

func newQueryRow(onTapped func(id string, mods fyne.KeyModifier), onMenu func(id string, pos fyne.Position)) *queryRow {
	qr := &queryRow{
		tint:     canvas.NewRectangle(color.Transparent),
		ct:       canvas.NewText("", theme.Color(theme.ColorNameForeground)),
		onTapped: onTapped,
		onMenu:   onMenu,
	}
	qr.tint.Hide()
	qr.ExtendBaseWidget(qr)
	return qr
}

// show fills the row in for node id: its label in the configured selection
// appearance when selected (an empty SelectionColor follows the theme's primary
// colour), over a tint when it is a row being looked for.
func (qr *queryRow) show(id string, model *resultsModel, sel *nodeSelection, cfg *Settings) {
	qr.nodeID = id
	qr.ct.Text = model.labelFor(id) + model.hiddenNote(id)
	qr.ct.TextSize = theme.TextSize()
	if sel.Selected(id) {
		if cfg.SelectionColor != "" {
			qr.ct.Color = hexToColor(cfg.SelectionColor)
		} else {
			qr.ct.Color = theme.Color(theme.ColorNamePrimary)
		}
		qr.ct.TextStyle = fyne.TextStyle{Bold: cfg.SelectionBold, Italic: cfg.SelectionItalic}
	} else {
		qr.ct.Color = theme.Color(theme.ColorNameForeground)
		qr.ct.TextStyle = fyne.TextStyle{}
	}
	if model.highlighted(id) {
		qr.tint.FillColor = matchTint()
		qr.tint.Show()
	} else {
		qr.tint.Hide()
	}
	qr.Refresh()
}

func (qr *queryRow) Tapped(*fyne.PointEvent) {
	if qr.onTapped != nil && qr.nodeID != "" {
		qr.onTapped(qr.nodeID, qr.mods)
	}
}

func (qr *queryRow) MouseDown(*desktop.MouseEvent) {}

func (qr *queryRow) MouseUp(e *desktop.MouseEvent) {
	qr.mods = e.Modifier
}

func (qr *queryRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.NewStack(qr.tint, container.New(rowLayout{}, qr.ct)))
}

func (qr *queryRow) TappedSecondary(e *fyne.PointEvent) {
	if qr.onMenu != nil && qr.nodeID != "" {
		qr.onMenu(qr.nodeID, e.AbsolutePosition)
	}
}
