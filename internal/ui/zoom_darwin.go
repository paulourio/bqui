//go:build darwin

package ui

import (
	"math"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// Font zoom: View ▸ Zoom In, Zoom Out and Actual Size act on the focused
// pane, ⌘-scroll on the pane under the pointer. The editor, the results
// (Grid and JSON tabs) and the table preview each keep a level, saved with
// the layout; other tables keep the theme's size.

// wireZoom connects the panes' ⌘-scrolls (NewShell).
func (s *Shell) wireZoom() {
	s.Editor.opts.OnZoomScroll = func(dy float64) { s.zoomScroll(app.ZoomEditor, dy) }
	s.Results.OnZoomScroll = func(dy float64) { s.zoomScroll(app.ZoomResults, dy) }
	s.JSON.OnZoomScroll = func(dy float64) { s.zoomScroll(app.ZoomResults, dy) }
	for _, grid := range s.Inspector.dataPanes() {
		grid.OnZoomScroll = func(dy float64) { s.zoomScroll(app.ZoomPreview, dy) }
	}
}

// ZoomIn enlarges the focused pane's text (View menu).
func (s *Shell) ZoomIn() { s.stepZoom(s.ZoomPane(), 1) }

// ZoomOut shrinks the focused pane's text (View menu).
func (s *Shell) ZoomOut() { s.stepZoom(s.ZoomPane(), -1) }

// ActualSize returns the focused pane's text to the theme's size (View
// menu).
func (s *Shell) ActualSize() { s.setZoom(s.ZoomPane(), 0) }

// Zoom returns each pane's zoom level (smoke checks).
func (s *Shell) Zoom() app.Zoom { return s.zoom }

// ZoomPane returns the pane that has keyboard focus, if it zooms.
func (s *Shell) ZoomPane() app.ZoomPane {
	fr := objc.Msg(s.Window, "firstResponder")
	if fr == objc.Nil || !objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSView")) ||
		objc.Send[bool](fr, "isHiddenOrHasHiddenAncestor") {
		return app.ZoomNone
	}

	in := func(v objc.ID) bool { return v != objc.Nil && objc.Send[bool](fr, "isDescendantOf:", v) }

	switch {
	case in(s.Editor.Web.View):
		return app.ZoomEditor
	case in(s.Results.Table.View), in(s.JSON.Table.View):
		return app.ZoomResults
	case in(s.Inspector.preview.Table.View), in(s.Inspector.parts.pane.Table.View):
		return app.ZoomPreview
	}

	return app.ZoomNone
}

// zoomEnabled reports whether a zoom step in dir (0: Actual Size) would
// change the focused pane (menu validation).
func (s *Shell) zoomEnabled(dir int) bool {
	p := s.ZoomPane()
	if p == app.ZoomNone {
		return false
	}

	level := s.zoom.Level(p)
	if dir == 0 {
		return level != 0
	}

	base := s.zoomBase(p)

	return app.ZoomedSize(base, app.StepZoom(base, level, dir)) != app.ZoomedSize(base, level)
}

// zoomBase is pane p's unzoomed font size: the theme's, else the
// interface size's (0 before a theme applies).
func (s *Shell) zoomBase(p app.ZoomPane) float64 {
	if s.Theme == nil {
		return 0
	}

	if p == app.ZoomEditor {
		return s.Theme.Fonts.Editor(appkit.UIFontSize())
	}

	return s.Theme.Fonts.Grid(appkit.UIFontSize())
}

func (s *Shell) stepZoom(p app.ZoomPane, dir int) {
	if base := s.zoomBase(p); base > 0 {
		s.setZoom(p, app.StepZoom(base, s.zoom.Level(p), dir))
	}
}

// setZoom sets pane p's level, applies it and saves it with the layout.
func (s *Shell) setZoom(p app.ZoomPane, level int) {
	if p == app.ZoomNone || level == s.zoom.Level(p) {
		return
	}

	s.zoom = s.zoom.With(p, level)
	s.applyZoomPane(p)

	z := s.zoom
	s.updateUI(func(u *store.UIState) { z.Save(u) })
}

// zoomScroll turns a ⌘-scroll over pane p into zoom steps.
func (s *Shell) zoomScroll(p app.ZoomPane, dy float64) {
	steps := s.zoomWheels[p].Scroll(dy)

	for ; steps > 0; steps-- {
		s.stepZoom(p, 1)
	}

	for ; steps < 0; steps++ {
		s.stepZoom(p, -1)
	}
}

// applyZoom gives every zoomable pane its size (theme changes, launch,
// layout reset).
func (s *Shell) applyZoom() {
	for _, p := range []app.ZoomPane{app.ZoomEditor, app.ZoomResults, app.ZoomPreview} {
		s.applyZoomPane(p)
	}
}

func (s *Shell) applyZoomPane(p app.ZoomPane) {
	size := app.ZoomedSize(s.zoomBase(p), s.zoom.Level(p))
	if size <= 0 {
		return
	}

	switch p {
	case app.ZoomEditor:
		s.Editor.SetFontSize(size)
	case app.ZoomResults:
		s.setGridFont(s.fonts.results, size)
	case app.ZoomPreview:
		for _, grid := range s.Inspector.dataPanes() {
			grid.SetFontFamily(s.fonts.results)
			grid.SetFontSize(size)
		}
	case app.ZoomNone:
	}
}

// wheelPoints converts a scroll-wheel delta to points: a trackpad's are
// already, a mouse wheel's are lines.
func wheelPoints(dy float64, precise bool) float64 {
	if precise {
		return dy
	}

	return dy * app.ZoomLinePoints
}

// gridRowHeight is a grid's row height for a cell font size in the
// system's grid font.
func gridRowHeight(size float64) float64 { return max(minGridRowHeight, size+gridRowPadding) }

// tableRowHeight is t's row height: gridRowHeight of its size, taller when
// its font family's line needs it (a family with tall ascenders, such as
// IBM Plex Mono, outgrows size + padding at large sizes).
func tableRowHeight(t *appkit.Table) float64 {
	return max(gridRowHeight(t.FontSize()), math.Ceil(t.LineHeight())+gridLinePadding)
}
