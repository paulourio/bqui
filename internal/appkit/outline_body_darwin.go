//go:build darwin

package appkit

import (
	"math"
	"strings"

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
	tv        objc.ID // the NSTextView (the cell holds it)
	height    objc.ID // the text view's height constraint (the cell holds it)
	col       objc.ID // the column it was last shown in (the outline holds it)
	width     float64 // the text width height was measured at (0: none)
	font      objc.ID
	mono      bool
	data      bool
	italic    bool
	charWrap  bool
	toolTip   string
	plainText string
	spans     []bodySpan
}

type bodySpan struct {
	text    string
	color   objc.ID
	bg      objc.ID
	toolTip string
	link    string
	rng     objc.Range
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
	}, {
		Sel: "textView:clickedOnLink:atIndex:",
		Fn: func(self objc.ID, _ objc.SEL, tv, link objc.ID, _ uint64) bool {
			defer enterDelegate()()

			o, ok := bodyDelegates.Get(self)
			if !ok {
				return false
			}

			return o.bodyLink(tv, link)
		},
	}}
})

// bodyLink hands a click on a link in body text view tv to OnLink, on
// the next turn of the main loop: the handler may reload the row whose
// text view is still handling the click. True when the outline takes
// links.
func (o *Outline) bodyLink(tv, link objc.ID) bool {
	if o.opts.OnLink == nil {
		return false
	}

	item := uint64(0)
	if row := objc.Send[int64](o.View, "rowForView:", tv); row >= 0 {
		item = objc.Uint64(objc.Msg(o.View, "itemAtRow:", row))
	}

	text := ""
	if link != objc.Nil {
		text = objc.GoString(objc.Msg(link, "description"))
	}

	o.later(func() { o.opts.OnLink(item, text) })

	return true
}

// RestyleBody gives item's body cell in column the colours and
// backgrounds of spans, whose text must be the text it shows: only the
// attributes change, so the row keeps its height and AppKit lays out
// nothing again. It reports false when the cell's text differs (the
// caller reloads the row); a row with no cell view (scrolled away)
// needs nothing and reports true, since its next cell is made from
// the data source.
func (o *Outline) RestyleBody(item uint64, column string, spans []Span) bool {
	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String(column))

	if row < 0 || col < 0 {
		return true
	}

	cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, false)
	if cell == objc.Nil {
		return true
	}

	b, ok := o.bodies[cell]
	if !ok {
		return false
	}

	return o.restyleBodyCell(b, spans)
}

func (o *Outline) restyleBodyCell(b *bodyCell, spans []Span) bool {
	if b.restyleDiff(spans) {
		return true
	}

	plain, runs, extras, cached, length := compileBodySpans(spans)
	storage := objc.Msg(b.tv, "textStorage")

	if objc.Send[uint64](storage, "length") != length {
		return false
	}

	if b.plainText != "" {
		if b.plainText != plain {
			return false
		}
	} else if objc.GoString(objc.Msg(storage, "string")) != plain {
		return false
	}

	_, colorKey := attributeKeys()
	all := objc.Range{Length: length}

	objc.Msg(storage, "beginEditing")
	objc.Msg(storage, "addAttribute:value:range:", colorKey, textColor(false), all)

	for _, r := range runs {
		objc.Msg(storage, "addAttribute:value:range:", colorKey, r.color, r.rng)
	}

	objc.Msg(storage, "removeAttribute:range:", backgroundKey(), all)
	objc.Msg(storage, "removeAttribute:range:", toolTipKey(), all)
	objc.Msg(storage, "removeAttribute:range:", linkKey(), all)
	applyBodyExtras(storage, extras)

	objc.Msg(storage, "endEditing")
	b.plainText = plain
	b.spans = cached

	return true
}

func (b *bodyCell) restyleDiff(spans []Span) bool {
	if len(b.spans) == 0 || len(spans) != len(b.spans) {
		return false
	}

	changed := false

	for i := range spans {
		if spans[i].Text != b.spans[i].text {
			return false
		}

		if b.spans[i].rng.Length > 0 && (spans[i].Color != b.spans[i].color ||
			spans[i].Background != b.spans[i].bg ||
			spans[i].ToolTip != b.spans[i].toolTip ||
			spans[i].Link != b.spans[i].link) {
			changed = true
		}
	}

	if changed {
		b.applySpanDiff(spans)
	}

	return true
}

func (b *bodyCell) applySpanDiff(spans []Span) {
	storage := objc.Msg(b.tv, "textStorage")
	_, colorKey := attributeKeys()
	bgKey, tipKey, lnkKey := backgroundKey(), toolTipKey(), linkKey()
	labelCol := textColor(false)

	objc.Msg(storage, "beginEditing")

	for i := range spans {
		bs := &b.spans[i]
		if bs.rng.Length == 0 {
			continue
		}

		sp := spans[i]
		if sp.Color != bs.color {
			col := sp.Color
			if col == objc.Nil {
				col = labelCol
			}

			objc.Msg(storage, "addAttribute:value:range:", colorKey, col, bs.rng)
			bs.color = sp.Color
		}

		if sp.Background != bs.bg {
			setOptionalObjAttr(storage, bgKey, sp.Background, bs.rng)
			bs.bg = sp.Background
		}

		if sp.ToolTip != bs.toolTip {
			setOptionalStrAttr(storage, tipKey, sp.ToolTip, bs.rng)
			bs.toolTip = sp.ToolTip
		}

		if sp.Link != bs.link {
			setOptionalStrAttr(storage, lnkKey, sp.Link, bs.rng)
			bs.link = sp.Link
		}
	}

	objc.Msg(storage, "endEditing")
}

func setOptionalObjAttr(storage, key, val objc.ID, rng objc.Range) {
	if val == objc.Nil {
		objc.Msg(storage, "removeAttribute:range:", key, rng)

		return
	}

	objc.Msg(storage, "addAttribute:value:range:", key, val, rng)
}

func setOptionalStrAttr(storage, key objc.ID, val string, rng objc.Range) {
	if val == "" {
		objc.Msg(storage, "removeAttribute:range:", key, rng)

		return
	}

	objc.Msg(storage, "addAttribute:value:range:", key, nsString(val), rng)
}

// ClickBodyLink sends the text view of item's body cell in column the
// click on the link at index that AppKit sends its delegate (smoke
// checks and tests: it drives the real delegate binding). False when the
// cell is no body cell or has no link there.
func (o *Outline) ClickBodyLink(item uint64, column string, index uint64) bool {
	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String(column))

	if row < 0 || col < 0 {
		return false
	}

	cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)

	b, ok := o.bodies[cell]
	if !ok {
		return false
	}

	storage := objc.Msg(b.tv, "textStorage")
	if index >= objc.Send[uint64](storage, "length") {
		return false
	}

	link := objc.Msg(storage, "attribute:atIndex:effectiveRange:", linkKey(), index, objc.Nil)
	if link == objc.Nil {
		return false
	}

	return objc.Send[bool](objc.Msg(b.tv, "delegate"), "textView:clickedOnLink:atIndex:", b.tv, link, index)
}

// Attribute names of body cell spans (spanExtra).
func linkKey() objc.ID       { return constant("NSLinkAttributeName", "NSLink") }
func toolTipKey() objc.ID    { return constant("NSToolTipAttributeName", "NSToolTip") }
func backgroundKey() objc.ID { return constant("NSBackgroundColorAttributeName", "NSBackgroundColor") }

// addSpanExtras sets the backgrounds, tooltips and links of spans on
// text, which attributed made from the same spans; nothing when text is
// shorter than the spans say (a span AppKit did not take as sent).
func addSpanExtras(text objc.ID, spans []Span) { addSpanAttrs(text, spans, true) }

// addSpanBackgrounds sets only the backgrounds of spans on text: a text
// field shows neither per-range tooltips nor clickable links.
func addSpanBackgrounds(text objc.ID, spans []Span) { addSpanAttrs(text, spans, false) }

func addSpanAttrs(text objc.ID, spans []Span, all bool) {
	extras := spanExtras(spans)
	if len(extras) == 0 {
		return
	}

	if last := extras[len(extras)-1].rng; last.Location+last.Length > objc.Send[uint64](text, "length") {
		return
	}

	bg, tip, link := backgroundKey(), toolTipKey(), linkKey()

	for _, x := range extras {
		if x.background != objc.Nil {
			objc.Msg(text, "addAttribute:value:range:", bg, x.background, x.rng)
		}

		if !all {
			continue
		}

		if x.toolTip != "" {
			objc.Msg(text, "addAttribute:value:range:", tip, nsString(x.toolTip), x.rng)
		}

		if x.link != "" {
			objc.Msg(text, "addAttribute:value:range:", link, nsString(x.link), x.rng)
		}
	}
}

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
	b.toolTip = c.ToolTip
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
	// Links keep their span's colours, with no underline: only the
	// pointing hand says they can be clicked.
	objc.Msg(tv, "setLinkTextAttributes:", objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:",
		objc.Msg(objc.Cls("NSCursor"), "pointingHandCursor"), constant("NSCursorAttributeName", "NSCursor")))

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

	mode := lineBreakByWordWrapping
	if c.CharWrap {
		mode = lineBreakByCharWrapping
	}

	objc.WithPool(func() {
		text, plain, cached := bodyAttributed(spans, font, mode)
		b.plainText = plain
		b.spans = cached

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
	b.font = font
	b.mono = c.Mono
	b.data = c.Data
	b.italic = c.Italic
	b.charWrap = c.CharWrap
}

func bodyAttributed(spans []Span, font objc.ID, mode uint64) (attr objc.ID, plain string, cached []bodySpan) {
	if font == objc.Nil {
		font, _, _ = gridFonts()
	}

	plain, runs, extras, cached, length := compileBodySpans(spans)

	s := objc.String(plain)
	if s == objc.Nil || objc.Send[uint64](s, "length") != length {
		out := attributedPerSpan(spans, font)
		addSpanExtras(out, spans)
		applyBodyParagraphStyle(out, mode)

		return out, "", nil
	}

	out := objc.MsgIDs(objc.Msg(objc.Cls("NSMutableAttributedString"), "alloc"),
		"initWithString:attributes:", s, spanAttributes(font))

	objc.Msg(out, "beginEditing")

	_, colorKey := attributeKeys()
	for _, r := range runs {
		objc.Msg(out, "addAttribute:value:range:", colorKey, r.color, r.rng)
	}

	applyBodyExtras(out, extras)
	applyBodyParagraphStyle(out, mode)

	objc.Msg(out, "endEditing")

	return objc.Msg(out, "autorelease"), plain, cached
}

func compileBodySpans(spans []Span) (plain string, runs []colorRun, extras []spanExtra, cached []bodySpan, length uint64) {
	total := 0
	for _, sp := range spans {
		total += len(sp.Text)
	}

	var b strings.Builder

	b.Grow(total)
	cached = make([]bodySpan, len(spans))

	for i, sp := range spans {
		t, n := cleanSpanText(sp.Text)
		if n == 0 {
			cached[i] = bodySpan{text: sp.Text, color: sp.Color, bg: sp.Background, toolTip: sp.ToolTip, link: sp.Link}

			continue
		}

		rng := nsRange{Location: length, Length: n}
		cached[i] = bodySpan{text: sp.Text, color: sp.Color, bg: sp.Background, toolTip: sp.ToolTip, link: sp.Link, rng: rng}
		b.WriteString(t)

		if sp.Color != objc.Nil {
			if k := len(runs) - 1; k >= 0 && runs[k].color == sp.Color && runs[k].rng.Location+runs[k].rng.Length == length {
				runs[k].rng.Length += n
			} else {
				runs = append(runs, colorRun{color: sp.Color, rng: rng})
			}
		}

		if sp.Background != objc.Nil || sp.ToolTip != "" || sp.Link != "" {
			extras = append(extras, spanExtra{rng: rng, background: sp.Background, toolTip: sp.ToolTip, link: sp.Link})
		}

		length += n
	}

	return b.String(), runs, extras, cached, length
}

func applyBodyExtras(text objc.ID, extras []spanExtra) {
	if len(extras) == 0 {
		return
	}

	bg, tip, link := backgroundKey(), toolTipKey(), linkKey()
	nsStrings := make(map[string]objc.ID, 64)
	intern := func(s string) objc.ID {
		if id, ok := nsStrings[s]; ok {
			return id
		}

		id := nsString(s)
		nsStrings[s] = id

		return id
	}

	for _, x := range extras {
		if x.background != objc.Nil {
			objc.Msg(text, "addAttribute:value:range:", bg, x.background, x.rng)
		}

		if x.toolTip != "" {
			objc.Msg(text, "addAttribute:value:range:", tip, intern(x.toolTip), x.rng)
		}

		if x.link != "" {
			objc.Msg(text, "addAttribute:value:range:", link, intern(x.link), x.rng)
		}
	}
}

func applyBodyParagraphStyle(text objc.ID, mode uint64) {
	style := objc.Msg(objc.Msg(objc.Cls("NSMutableParagraphStyle"), "alloc"), "init")
	objc.Msg(style, "setLineBreakMode:", mode)
	objc.Msg(text, "addAttribute:value:range:", objc.String("NSParagraphStyle"), style,
		objc.Range{Length: objc.Send[uint64](text, "length")})
	objc.Release(style)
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
