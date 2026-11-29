package app

import (
	"math"

	"github.com/paulourio/bqui/internal/store"
)

// Font zoom. The editor, the results (grid and JSON) and the table
// preview each keep a zoom level: points added to the theme's font size
// for that pane, clamped to [MinZoomFont, MaxZoomFont]. Level 0 is
// Actual Size.

// Font size bounds of a zoomed pane.
const (
	MinZoomFont = 8.0
	MaxZoomFont = 32.0
)

// ZoomPane names a pane with its own zoom level.
type ZoomPane int

// Zoomable panes.
const (
	ZoomNone ZoomPane = iota
	ZoomEditor
	ZoomResults
	ZoomPreview
)

// Zoom holds each pane's zoom level in points (0: Actual Size).
type Zoom struct {
	Editor, Results, Preview int
}

// Level returns pane p's level (0 for ZoomNone).
func (z Zoom) Level(p ZoomPane) int {
	switch p {
	case ZoomEditor:
		return z.Editor
	case ZoomResults:
		return z.Results
	case ZoomPreview:
		return z.Preview
	case ZoomNone:
	}

	return 0
}

// With returns z with pane p at level.
func (z Zoom) With(p ZoomPane, level int) Zoom {
	switch p {
	case ZoomEditor:
		z.Editor = level
	case ZoomResults:
		z.Results = level
	case ZoomPreview:
		z.Preview = level
	case ZoomNone:
	}

	return z
}

// ZoomOf returns the zoom levels saved in a layout.
func ZoomOf(u store.UIState) Zoom {
	return Zoom{Editor: u.EditorZoom, Results: u.ResultsZoom, Preview: u.PreviewZoom}
}

// Save records z in a layout.
func (z Zoom) Save(u *store.UIState) {
	u.EditorZoom, u.ResultsZoom, u.PreviewZoom = z.Editor, z.Results, z.Preview
}

// ZoomedSize returns the font size of a pane at level whose theme size is
// base. A base of 0 or less (no theme yet) is returned as is.
func ZoomedSize(base float64, level int) float64 {
	if base <= 0 {
		return base
	}

	return min(max(base+float64(level), MinZoomFont), MaxZoomFont)
}

// StepZoom returns the level one step from level: dir > 0 zooms in, dir <
// 0 out. A level beyond the bounds for base (saved with another theme) is
// first brought back inside, so no step is lost to the clamp; at a bound
// the level stays.
func StepZoom(base float64, level, dir int) int {
	if base <= 0 {
		return level
	}

	lo, hi := int(math.Ceil(MinZoomFont-base)), int(math.Floor(MaxZoomFont-base))
	if lo > hi {
		return 0
	}

	level = min(max(level, lo), hi)

	switch {
	case dir > 0 && level < hi:
		level++
	case dir < 0 && level > lo:
		level--
	}

	return level
}

// Scroll-wheel zoom.
const (
	// ZoomWheelPoints is the scroll distance of one zoom step.
	ZoomWheelPoints = 40.0
	// ZoomLinePoints converts a line-based wheel delta (a mouse wheel
	// notch) to points.
	ZoomLinePoints = 40.0
	// maxWheelSteps bounds the steps one wheel event takes.
	maxWheelSteps = 3
)

// ZoomWheel turns ⌘-scroll distances into zoom steps. The zero value is
// ready to use.
type ZoomWheel struct{ acc float64 }

// Scroll adds a scroll distance in points (positive zooms in, the sign of
// NSEvent's scrollingDeltaY) and returns the steps it completes (positive:
// in), at most maxWheelSteps either way. Reversing direction drops the
// distance left over from the other one.
func (w *ZoomWheel) Scroll(dy float64) int {
	if math.IsNaN(dy) || math.IsInf(dy, 0) || dy == 0 {
		return 0
	}

	if (w.acc > 0) != (dy > 0) {
		w.acc = 0
	}

	w.acc += dy

	steps := int(w.acc / ZoomWheelPoints)
	w.acc -= float64(steps) * ZoomWheelPoints

	if steps > maxWheelSteps || steps < -maxWheelSteps {
		steps = min(max(steps, -maxWheelSteps), maxWheelSteps)
		w.acc = 0
	}

	return steps
}
