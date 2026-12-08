//go:build darwin

package ui

import (
	"math"
	"slices"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// columnFit keeps an outline's columns fitted to the rows on show. Each
// column wants its content on one line (appkit.Outline.ContentWidths,
// header included); a fill column takes the width left over, or gives
// width up first when the columns do not fit. A column the user sized by
// hand keeps its width. The fit reruns when the outline's width changes,
// and after Soon once rows expand or collapse.
type columnFit struct {
	o    *appkit.Outline
	post func(func()) // main-thread dispatch (Shell.main)
	opts columnFitOptions

	fitting bool    // a fit is running (column resizes call back)
	pending bool    // Soon queued a fit
	lastW   float64 // the width last fitted to
}

// columnNoAutoresizing is NSTableViewNoColumnAutoresizing.
const columnNoAutoresizing uint64 = 0

const (
	outlineMaxExplicitFit = 1200.0
	outlineBaseUIFont     = 12.0
)

type columnFitOptions struct {
	// Fill lists the columns that take spare width, in preference: the
	// first one shown and not sized by hand fills. Without one the last
	// column fills (unless FillToContent is set).
	Fill []string
	// Min is how narrow each column may get before the columns overflow
	// the pane (absent: 0).
	Min map[string]float64
	// Max caps the width a column asks for (absent: no cap), for a
	// column whose longest rows should wrap or clip.
	Max map[string]float64
	// Keep lists columns never narrower than their content: codes that
	// do not wrap.
	Keep []string
	// Overflow keeps every column at least as wide as its content; past
	// the pane's width the outline scrolls sideways (its rows do not
	// wrap).
	Overflow bool
	// FillToContent caps spare-width expansion of Fill columns at their
	// full measured content width (before Max), and prevents non-Fill
	// columns from expanding when the pane widens past the columns' widths.
	FillToContent bool
}

// newColumnFit fits o's columns from now on; call Fit after o's rows
// change.
func newColumnFit(o *appkit.Outline, post func(func()), opts columnFitOptions) *columnFit {
	f := &columnFit{o: o, post: post, opts: opts}

	if opts.Overflow {
		// AppKit would squeeze the last column back into the pane; the fit
		// sizes every column itself, and refits when the pane resizes.
		objc.Msg(o.View, "setColumnAutoresizingStyle:", columnNoAutoresizing)
	}

	o.SetOnHeaderDividerDoubleClick(f.FitColumn)

	objc.Msg(o.Scroll, "setPostsFrameChangedNotifications:", true)
	resized := objc.TargetFor(o.Scroll, func(objc.ID) { f.fitIfResized() })
	objc.Msg(objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter"),
		"addObserver:selector:name:object:",
		resized, objc.Sel(objc.ActionSelector), objc.String("NSViewFrameDidChangeNotification"), o.Scroll)

	return f
}

// width is the width the columns share (0 before layout).
func (f *columnFit) width() float64 {
	if w := appkit.ViewBounds(objc.Msg(f.o.Scroll, "contentView")).Size.Width; w > 0 {
		return w
	}

	return appkit.ViewBounds(f.o.Scroll).Size.Width
}

func (f *columnFit) fitIfResized() {
	if avail := f.width(); avail <= 0 || math.Abs(avail-f.lastW) <= 0.5 {
		return
	}

	if f.fit(false) {
		// Outside the frame-change callback: rows wrap to the new widths.
		f.post(func() { f.o.InvalidateRowHeights() })
	}
}

// Soon refits once the outline settles after items expand or collapse
// (an Option-click fires one notification per item).
func (f *columnFit) Soon() {
	if f.pending {
		return
	}

	f.pending = true

	f.post(func() {
		f.pending = false
		f.Fit(true)
	})
}

// Fit sizes the shown columns to the rows on show. Rows measured at the
// old widths are measured again; with invalidate, rows are also asked
// for their heights when no width changed (new rows).
func (f *columnFit) Fit(invalidate bool) {
	f.fit(invalidate)
}

func (f *columnFit) fit(invalidate bool) bool {
	avail := f.width()
	if f.fitting || avail <= 0 {
		return false
	}

	f.fitting = true
	defer func() { f.fitting = false }()

	f.lastW = avail

	want := f.o.ContentWidths(f.skipContentColumns()...)
	ids, needs := f.needs(want)

	spacing := objc.Send[appkit.Size](f.o.View, "intercellSpacing").Width
	widths := app.FitColumns(max(0, avail-float64(len(ids))*spacing), needs)

	changed := false

	for i, id := range ids {
		changed = changed || math.Abs(f.o.ColumnWidth(id)-widths[i]) > 0.5
		f.o.SetColumnWidth(id, widths[i])
	}

	// Rows measured at the old widths (a long value shown while its
	// column was narrow) would keep their wrapped heights.
	switch {
	case changed:
		f.o.RemeasureRowHeights()
	case invalidate:
		f.o.InvalidateRowHeights()
	}

	return changed
}

func (f *columnFit) scaledCap(base float64) float64 {
	return math.Ceil(base * max(1, appkit.UISize(outlineBaseUIFont)/outlineBaseUIFont))
}

// FitColumn sizes column id to its full visible content width (bounded by
// outlineMaxExplicitFit scaled with the UI font), leaving other columns
// unchanged in Overflow mode (and refitting the fill column otherwise).
// When the full width fits within the column's default cap, manual sizing is
// cleared; otherwise it is held as a user width so panel resizes do not snap
// it back to the default cap.
func (f *columnFit) FitColumn(id string) {
	if f == nil || f.fitting || id == "" {
		return
	}

	want := f.o.ContentWidths()
	raw, ok := want[id]
	if !ok {
		return
	}

	target := min(math.Ceil(max(raw, f.opts.Min[id])), f.scaledCap(outlineMaxExplicitFit))

	defaultCap := 0.0
	if m, has := f.opts.Max[id]; has {
		defaultCap = f.scaledCap(m)
	}

	if defaultCap > 0 && target > defaultCap {
		f.o.SetUserWidth(id, target)
	} else {
		f.o.SetUserWidth(id, 0)
	}

	if !f.opts.Overflow {
		f.Fit(true)

		return
	}

	f.fitting = true
	changed := math.Abs(f.o.ColumnWidth(id)-target) > 0.5
	if changed {
		f.o.SetColumnWidth(id, target)
	}
	f.fitting = false

	if changed {
		f.o.RemeasureRowHeights()
	}
}

// skipContentColumns returns the active non-overflow Fill column (if any) so
// ContentWidths skips measuring every row of a column whose width is derived
// solely from the remaining budget.
func (f *columnFit) skipContentColumns() []string {
	if f.opts.Overflow {
		return nil
	}

	for _, id := range f.opts.Fill {
		col := objc.Msg(f.o.View, "tableColumnWithIdentifier:", objc.String(id))
		if col == objc.Nil || objc.Send[bool](col, "isHidden") {
			continue
		}

		if _, hand := f.o.UserWidth(id); hand {
			continue
		}

		if slices.Contains(f.opts.Keep, id) {
			return nil
		}

		return []string{id}
	}

	return nil
}

// needs turns content widths into FitColumns needs, in display order.
func (f *columnFit) needs(want map[string]float64) ([]string, []app.ColumnNeed) {
	fill := ""

	for _, id := range f.opts.Fill {
		if _, shown := want[id]; !shown {
			continue
		}

		if _, hand := f.o.UserWidth(id); !hand {
			fill = id

			break
		}
	}

	var (
		ids   []string
		needs []app.ColumnNeed
	)

	for _, id := range f.o.ColumnOrder() {
		raw, shown := want[id]
		if !shown {
			continue
		}

		ids = append(ids, id)
		needs = append(needs, f.needFor(id, raw, id == fill))
	}

	return ids, needs
}

func (f *columnFit) needFor(id string, raw float64, isFill bool) app.ColumnNeed {
	if hand, ok := f.o.UserWidth(id); ok {
		need := app.ColumnNeed{Want: hand, Min: hand}
		if f.opts.FillToContent {
			need.FillMax = hand
		}

		return need
	}

	w := raw
	if m, ok := f.opts.Max[id]; ok {
		w = min(w, f.scaledCap(m))
	}

	need := app.ColumnNeed{Want: w, Min: f.opts.Min[id], Fill: isFill}
	if f.opts.Overflow || slices.Contains(f.opts.Keep, id) {
		need.Min = max(need.Min, w)
	}

	if f.opts.FillToContent {
		if isFill {
			need.FillMax = max(need.Min, raw)
		} else {
			need.FillMax = need.Min
		}
	}

	return need
}
