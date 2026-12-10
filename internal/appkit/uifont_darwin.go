//go:build darwin

package appkit

import (
	"math"
	"strconv"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
)

// The interface font size ([ui.appearance] font_size). Every text size in
// appkit and ui is designed for theme.DefaultUIFontSize: constructors pass
// it through UISize, controls that keep AppKit's own font go through
// FitUIFont, and RescaleWindows moves views that already exist when the
// size changes.

// uiFontSize is the interface font size in points (main thread).
var uiFontSize = theme.DefaultUIFontSize

// UIFontSize returns the interface font size.
func UIFontSize() float64 { return uiFontSize }

// UISize returns a text size designed for the default interface size at
// the current one.
func UISize(size float64) float64 { return theme.Scaled(size, uiFontSize) }

// uiScaled reports whether the interface size differs from the default.
func uiScaled() bool { return uiFontSize != theme.DefaultUIFontSize }

// uiCellTag distinguishes reusable cell identifiers by interface size, so
// a table never reuses a cell built at another size ("" at the default).
// Sizes are whole points between the bounds, so the identifiers stay a
// small fixed set.
func uiCellTag() string {
	if !uiScaled() {
		return ""
	}

	return "@" + strconv.FormatFloat(uiFontSize, 'f', -1, 64)
}

// uiScale is the factor UISize applies.
func uiScale() float64 { return uiFontSize / theme.DefaultUIFontSize }

// SetUIFontSize changes the interface font size for views created from now
// on and drops the fonts cached at the old size. It reports whether the
// size changed; RescaleWindows then moves the existing views.
func SetUIFontSize(size float64) bool {
	size = min(max(size, theme.MinUIFontSize), theme.MaxUIFontSize)
	if size == uiFontSize {
		return false
	}

	uiFontSize = size

	if textViewFont != objc.Nil {
		objc.Release(textViewFont)
		textViewFont = objc.Nil
	}

	releaseHeaderAttrs()
	releaseSpanAttrs()
	releaseBoldFonts()
	clear(textHeights)

	return true
}

// uiSystemFont is the regular system font at the interface size.
func uiSystemFont() objc.ID {
	size := objc.Send[float64](objc.Cls("NSFont"), "systemFontSize")

	return objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", UISize(size))
}

// UIFont returns the system font at a size designed for the default
// interface size (mono: the monospaced variant).
func UIFont(size, weight float64, mono bool) objc.ID {
	return SystemFont(UISize(size), weight, mono)
}

// FitUIFont scales the font a control got from AppKit (system size) to the
// interface size. At the default size it leaves the control alone.
func FitUIFont(v objc.ID) {
	if uiScaled() {
		scaleFont(v, uiScale())
	}
}

// scaleFont multiplies a control's or text view's font size by ratio.
func scaleFont(v objc.ID, ratio float64) {
	font := objc.Msg(v, "font")
	if font == objc.Nil {
		return
	}

	size := objc.Send[float64](font, "pointSize") * ratio
	fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")
	objc.MsgIDs(v, "setFont:", objc.Msg(fm, "convertFont:toSize:", font, size))
}

// UIRescaler is a view owner that resizes its own text when the interface
// size changes: a canvas handler, or a list whose rows AppKit does not
// keep as subviews. ratio is new size / old size.
type UIRescaler interface {
	RescaleUI(ratio float64)
}

// RescaleWindows moves every window's views from the interface size old to
// the current one, after SetUIFontSize. Tables and outlines reload their
// rows; owners of rows kept outside the view tree (ViewList) rescale them
// with RescaleView.
func RescaleWindows(old float64) {
	if old <= 0 || old == uiFontSize {
		return
	}

	ratio := uiFontSize / old

	for _, w := range objc.ArrayItems(objc.Msg(objc.Msg(objc.Cls("NSApplication"), "sharedApplication"), "windows")) {
		if root := objc.Msg(w, "contentView"); root != objc.Nil {
			RescaleView(root, ratio)
			objc.Msg(root, "setNeedsLayout:", true)
		}
	}
}

// RescaleView multiplies the font size of v and every view under it by
// ratio. It does not descend into tables (their rows are reloaded or
// owned elsewhere) or web views (pages size their own text).
func RescaleView(v objc.ID, ratio float64) {
	if v == objc.Nil || ratio == 1 || math.IsNaN(ratio) || ratio <= 0 {
		return
	}

	switch {
	case isKind(v, "WKWebView"):
		return
	case isKind(v, "NSTableView"):
		rescaleTable(v)

		return
	}

	if h, ok := canvases.Get(v); ok {
		if r, ok := h.(UIRescaler); ok {
			r.RescaleUI(ratio)
		}
	}

	if isKind(v, "NSControl") || isKind(v, "NSTextView") {
		scaleFont(v, ratio)
	}

	if isKind(v, "NSSegmentedControl") {
		for i := range objc.Send[int64](v, "segmentCount") {
			w := objc.Send[float64](v, "widthForSegment:", i)
			objc.Msg(v, "setWidth:forSegment:", math.Ceil(w*ratio), i)
		}
	}

	objc.Msg(v, "invalidateIntrinsicContentSize")
	objc.Msg(v, "setNeedsDisplay:", true)

	for _, sub := range objc.ArrayItems(objc.Msg(v, "subviews")) {
		RescaleView(sub, ratio)
	}
}

// rescaleTable resizes a table's column titles and rows: Table and Outline
// reload their cells at the new size; a ViewList's owner rescales its
// rows. The header row keeps its height: its 28 points fit the titles up
// to the largest interface size.
func rescaleTable(v objc.ID) {
	if t, ok := tableByView.Get(v); ok {
		rescaleHeader(v)
		t.Reload()

		return
	}

	if o, ok := outlineViews.Get(v); ok {
		rescaleHeader(v)
		o.Reload(0)
		o.applyRowHeight() // after the reload: automatic heights measure the new cells
	}
}

// outlineRowHeight is an outline's row height at the default interface
// size, as AppKit lays it out (measured in the VM, macOS 26, with and
// without columns).
const (
	outlineRowHeight   = 24.0
	rowSizeStyleCustom = int64(0) // NSTableViewRowSizeStyleCustom
)

// applyRowHeight sizes the outline's rows for the interface size. At the
// default size AppKit's own row size style and height come back;
// otherwise the rows are outlineRowHeight scaled. Automatic row heights
// follow the cells.
func (o *Outline) applyRowHeight() {
	if o.opts.AutomaticRowHeights {
		o.InvalidateRowHeights()

		return
	}

	defer o.fitGroupRows() // a source list's group rows, after the others

	if !uiScaled() {
		objc.Msg(o.View, "setRowSizeStyle:", o.rowStyle0)
		objc.Msg(o.View, "setRowHeight:", o.rowHeight0)

		return
	}

	objc.Msg(o.View, "setRowSizeStyle:", rowSizeStyleCustom)
	objc.Msg(o.View, "setRowHeight:", math.Ceil(UISize(outlineRowHeight)))
}

// rescaleHeader gives a table's column titles their size: the interface
// size, or a Table's TitleFontSize, whose header row then fits them.
func rescaleHeader(table objc.ID) {
	header := objc.Msg(table, "headerView")
	if header == objc.Nil {
		return
	}

	t, _ := tableByView.Get(table)

	size := uiTitleSize()
	if t != nil {
		size = t.TitleFontSize()
	}

	for _, col := range objc.ArrayItems(objc.Msg(table, "tableColumns")) {
		setHeaderFont(objc.Msg(col, "headerCell"), t != nil && t.titleItalic(t.columnID(col)), size)
	}

	if t != nil {
		t.fitHeaderHeight()
	}

	objc.Msg(header, "setNeedsDisplay:", true)
}

// uiTitleSize is the column-title font size at the interface size.
func uiTitleSize() float64 { return UISize(headerFontSize) }

// fitHeaderCell gives a new column title the font size and, when italic,
// the italic header font (no change for an upright title at AppKit's own
// size).
func fitHeaderCell(cell objc.ID, italic bool, size float64) {
	if size != headerFontSize || italic {
		setHeaderFont(cell, italic, size)
	}
}

// setHeaderFont sets a column title in the header font at size, italic or
// upright. The header view resets its cells' fonts when it draws (macOS
// 26), so the font travels in an attributed title; an upright title at
// AppKit's own size is plain text again.
func setHeaderFont(cell objc.ID, italic bool, size float64) {
	title := objc.Msg(cell, "stringValue")
	if size == headerFontSize && !italic {
		objc.Msg(cell, "setStringValue:", title)

		return
	}

	fontKey, _ := attributeKeys()

	font := objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", size)
	if italic {
		fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")
		font = objc.Msg(fm, "convertFont:toHaveTrait:", font, italicFontMask)
	}

	attrs := objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", font, fontKey)
	str := objc.Msg(objc.Msg(objc.Cls("NSAttributedString"), "alloc"), "initWithString:attributes:", title, attrs)
	align := objc.Send[int64](cell, "alignment") // the title keeps its column's alignment
	objc.Msg(cell, "setAttributedStringValue:", str)
	objc.Msg(cell, "setAlignment:", align)
	objc.Release(str)
}

// isKind reports whether v is an instance of the class name (false when
// the class is not loaded).
func isKind(v objc.ID, name string) bool {
	c := objc.Cls(name)

	return c != objc.Nil && objc.Send[bool](v, "isKindOfClass:", c)
}
