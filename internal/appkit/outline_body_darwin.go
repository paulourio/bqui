//go:build darwin

package appkit

import (
	"math"

	"github.com/paulourio/bqui/internal/objc"
)

// Body cells show long wrapped text, such as a job's SQL, in a read-only
// TextKit 1 text view instead of a wrapping NSTextField.
//
// A wrapping NSTextField reports its height by typesetting its whole
// attributed string as one CoreText line before wrapping it
// (CTLineCreateWithAttributedString under cellSizeForBounds:), and AppKit
// asks again for each constraint update, each automatic row height and
// each draw. On macOS 26 that line costs time per color run, and more as
// runs grow: 55 KiB of SQL in 2,714 colored runs blocked the main thread
// for 11 s on an M1 (bug 02, 2026-12-04); macOS 27 does the same in
// about 0.1 s. TextKit 1 typesets line by line, and the outline sets the
// cell's height itself (bodyCell.measure), so AppKit never measures the
// text: it lays it out once per text and column width.

const bodyCellID = "BQUIBodyCell"

// bodyCell is a live body cell's state. Its cell's text view is pinned
// to the cell's edges, and height holds the view at the height its text
// needs at width.
type bodyCell struct {
	tv     objc.ID // the NSTextView (the cell holds it)
	height objc.ID // the text view's height constraint (the cell holds it)
	col    objc.ID // the column it was last shown in (the outline holds it)
	width  float64 // the text width height was measured at (0: none)
}

// bodyDelegates maps each outline's text view delegate to its outline.
var bodyDelegates objc.Registry[*Outline]

var bodyDelegateClass = objc.LazyClass("BQUIBodyTextDelegate", "NSObject", []string{"NSTextViewDelegate"}, func() []objc.Method {
	return []objc.Method{{
		Sel: "textView:menu:forEvent:atIndex:",
		Fn: func(self objc.ID, _ objc.SEL, tv, _, _ objc.ID, _ uint64) objc.ID {
			defer enterDelegate()()

			o, ok := bodyDelegates.Get(self)
			if !ok {
				return readOnlyTextMenu()
			}

			return o.bodyMenu(tv)
		},
	}}
})

// bodyTextDelegate returns the outline's text view delegate, made on
// first use and kept as long as the outline view.
func (o *Outline) bodyTextDelegate() objc.ID {
	if o.bodyDelegate == objc.Nil {
		d := objc.Msg(objc.Msg(bodyDelegateClass(), "alloc"), "init")
		bodyDelegates.Bind(d, o)
		o.bodyDelegate = objc.Own(o.View, d)
	}

	return o.bodyDelegate
}

// bodyMenu is the context menu of the body text view tv: the outline's
// menu for tv's row, after Copy when text is selected, so a right-click
// on a body offers the same items as on the rest of its row.
func (o *Outline) bodyMenu(tv objc.ID) objc.ID {
	menu := objc.Msg(newMenu(""), "autorelease")

	if objc.Send[objc.Range](tv, "selectedRange").Length > 0 {
		addItem(menu, MenuItem{Title: "Copy", Symbol: "doc.on.doc", Action: "copy:"})
		addItem(menu, MenuItem{})
	}

	if o.opts.Menu == nil {
		addItem(menu, MenuItem{Title: "Select All", Symbol: "selection.pin.in.out", Action: "selectAll:"})

		return menu
	}

	item := uint64(0)
	if row := objc.Send[int64](o.View, "rowForView:", tv); row >= 0 {
		item = objc.Uint64(objc.Msg(o.View, "itemAtRow:", row))
	}

	for _, it := range o.opts.Menu(item) {
		addItem(menu, it)
	}

	return menu
}

// showBody returns a body cell showing c in column col, reusing one when
// AppKit has one to spare.
func (o *Outline) showBody(ov, col objc.ID, c CellText) objc.ID {
	cell := objc.MsgIDs(ov, "makeViewWithIdentifier:owner:", objc.StaticString(bodyCellID), objc.Nil)

	b, ok := o.bodies[cell]
	if cell == objc.Nil || !ok {
		cell, b = o.newBodyCell()
	}

	b.col = col
	b.setText(c, cellFont(c, o.dataFamily))
	b.measure(bodyWidth(col))
	objc.Msg(cell, "setToolTip:", stringOrNil(c.ToolTip))

	return cell
}

// newBodyCell builds an empty body cell and records it in o.bodies until
// AppKit frees it.
func (o *Outline) newBodyCell() (objc.ID, *bodyCell) {
	cell := objc.New("NSTableCellView")
	SetIdentifier(cell, bodyCellID)

	// TextKit 1, chosen at init: see NewTextView for TextKit 2's cost.
	tv := objc.Msg(objc.Msg(objc.Cls("NSTextView"), "alloc"), "initUsingTextLayoutManager:", false)
	UseAutoLayout(tv)
	objc.Msg(tv, "setEditable:", false)
	objc.Msg(tv, "setSelectable:", true)
	objc.Msg(tv, "setRichText:", false)
	objc.Msg(tv, "setDrawsBackground:", false)
	objc.Msg(tv, "setContinuousSpellCheckingEnabled:", false)
	objc.Msg(tv, "setGrammarCheckingEnabled:", false)
	objc.Msg(tv, "setVerticallyResizable:", false)
	objc.Msg(tv, "setHorizontallyResizable:", false)
	objc.Msg(tv, "setTextContainerInset:", Size{})
	objc.Msg(tv, "setDelegate:", o.bodyTextDelegate())

	// The text fills the view's width exactly, so the width measured is
	// the width drawn.
	tc := objc.Msg(tv, "textContainer")
	objc.Msg(tc, "setLineFragmentPadding:", 0.0)
	objc.Msg(tc, "setWidthTracksTextView:", true)
	objc.Msg(objc.Msg(tv, "layoutManager"), "setAllowsNonContiguousLayout:", true)

	objc.Msg(cell, "addSubview:", tv)
	objc.Release(tv)

	height := EqualConst(Anchor(tv, "heightAnchor"), 0)
	Activate(
		Equal(Anchor(tv, "leadingAnchor"), Anchor(cell, "leadingAnchor"), bodyInset),
		Equal(Anchor(tv, "trailingAnchor"), Anchor(cell, "trailingAnchor"), -bodyInset),
		Equal(Anchor(tv, "topAnchor"), Anchor(cell, "topAnchor"), cellPad),
		Equal(Anchor(tv, "bottomAnchor"), Anchor(cell, "bottomAnchor"), -cellPad),
		height,
	)

	b := &bodyCell{tv: tv, height: height}

	if o.bodies == nil {
		o.bodies = make(map[objc.ID]*bodyCell)
	}

	o.bodies[cell] = b
	objc.Tie(cell, func() { delete(o.bodies, cell) })

	return objc.Msg(cell, "autorelease"), b
}

// bodyInset is the space between a body cell's edges and its text, as
// text cells leave beside their text field.
const bodyInset = 2.0

// bodyWidth is the text width of a body cell in col: the column's width
// (a cell view spans its column; the cell spacing lies outside it) less
// the cell's insets. TestOutlineBodyCell checks it against the view.
func bodyWidth(col objc.ID) float64 {
	return max(0, objc.Send[float64](col, "width")-2*bodyInset)
}

// setText shows c's spans (or its plain text) in font, wrapping as c
// says, and forgets the measured height.
func (b *bodyCell) setText(c CellText, font objc.ID) {
	spans := c.Spans
	if len(spans) == 0 {
		spans = []Span{{Text: c.Text}}
	}

	objc.WithPool(func() {
		text := attributed(spans, font)

		mode := lineBreakByWordWrapping
		if c.CharWrap {
			mode = lineBreakByCharWrapping
		}

		style := objc.Msg(objc.Msg(objc.Cls("NSMutableParagraphStyle"), "alloc"), "init")
		objc.Msg(style, "setLineBreakMode:", mode)
		objc.Msg(text, "addAttribute:value:range:", objc.String("NSParagraphStyle"), style,
			objc.Range{Length: objc.Send[uint64](text, "length")})
		objc.Release(style)

		// Emptying first avoids NSMutableAttributedString's quadratic
		// replace of many runs by many runs (TextView.replaceStorage).
		storage := objc.Msg(b.tv, "textStorage")
		if n := objc.Send[uint64](storage, "length"); n > 0 {
			objc.Msg(storage, "deleteCharactersInRange:", objc.Range{Length: n})
		}

		objc.Msg(storage, "setAttributedString:", text)
		objc.Msg(b.tv, "setSelectedRange:", objc.Range{})
	})

	b.width = 0
}

// measure lays the text out at width and sets the cell's height to fit
// it, unless it already fits that width.
func (b *bodyCell) measure(width float64) {
	if width <= 0 || math.Abs(width-b.width) <= 0.5 {
		return
	}

	b.width = width

	tc := objc.Msg(b.tv, "textContainer")
	lm := objc.Msg(b.tv, "layoutManager")

	objc.Msg(tc, "setContainerSize:", Size{Width: width, Height: noWrapSize})
	objc.Msg(lm, "ensureLayoutForTextContainer:", tc)
	h := math.Ceil(objc.Send[Rect](lm, "usedRectForTextContainer:", tc).Size.Height)

	objc.Msg(b.height, "setConstant:", h)
}

// resizeBodies measures the body cells shown in col again at its new
// width (the row heights follow: onColumnDidResize remeasures them).
func (o *Outline) resizeBodies(col objc.ID) {
	if len(o.bodies) == 0 || col == objc.Nil {
		return
	}

	w := bodyWidth(col)

	for _, b := range o.bodies {
		if b.col == col {
			b.measure(w)
		}
	}
}

// BodyHeights returns the text heights of the body cells shown and the
// widths they were measured at (tests and the profile).
func (o *Outline) BodyHeights() (heights, widths []float64) {
	for _, b := range o.bodies {
		heights = append(heights, objc.Send[float64](b.height, "constant"))
		widths = append(widths, b.width)
	}

	return heights, widths
}

// CellAttributedString returns the text an outline cell shows (a body
// cell's text storage or a text cell's attributed value; nil without
// either), for checks of its colors and fonts.
func CellAttributedString(cell objc.ID) objc.ID {
	if cell == objc.Nil {
		return objc.Nil
	}

	if tf := objc.Msg(cell, "textField"); tf != objc.Nil {
		return objc.Msg(tf, "attributedStringValue")
	}

	tv := objc.Msg(objc.Msg(cell, "subviews"), "firstObject")
	if tv != objc.Nil && objc.Send[bool](tv, "isKindOfClass:", objc.Cls("NSTextView")) {
		return objc.Msg(tv, "textStorage")
	}

	return objc.Nil
}
