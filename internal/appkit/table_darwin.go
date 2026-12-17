//go:build darwin

package appkit

import (
	"math"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/objc"
)

// TableSource feeds a Table from Go. Rows are visual lines.
type TableSource interface {
	NumberOfRows() int
	CellText(row int, column string) CellText
	// RowSeparator reports whether a line ends a logical row (border below).
	RowSeparator(row int) bool
}

// TableColumn describes one column of a Table.
type TableColumn struct {
	ID       string
	Title    string
	ToolTip  string
	Width    float64
	MinWidth float64
	MaxWidth float64
	// Fixed columns keep their width under auto-fit (a row-number gutter).
	Fixed bool
	// Fill columns take the table's spare width as the table grows or
	// shrinks, down to MinWidth; the other columns keep theirs. A table
	// without a Fill column never resizes its columns itself.
	Fill bool
	// Align aligns the title (AlignAuto: AppKit's natural alignment).
	Align CellAlign
	// Italic sets the title in italics (a results column shown in a
	// display format rather than as raw values).
	Italic bool
	// Sortable titles send their clicks to TableOptions.OnHeaderClick.
	Sortable bool
}

// CellAlign is a grid cell's or column title's horizontal alignment.
type CellAlign uint8

// Alignments. AlignAuto leaves cells to CellText.Right and titles to
// AppKit's natural alignment.
const (
	AlignAuto CellAlign = iota
	AlignLeft
	AlignCenter
	AlignRight
)

// textAlignment is the NSTextAlignment of a, or auto's for AlignAuto.
func (a CellAlign) textAlignment(auto int64) int64 {
	switch a {
	case AlignLeft:
		return TextAlignmentLeft
	case AlignCenter:
		return TextAlignmentCenter
	case AlignRight:
		return TextAlignmentRight
	default:
		return auto
	}
}

// textAlignmentNatural is NSTextAlignmentNatural, the same on every
// architecture.
const textAlignmentNatural = int64(4)

// TableOptions configures a Table.
type TableOptions struct {
	// Copy returns the text for ⌘C / Edit ▸ Copy given the selected rows.
	Copy func(rows []int) string
	// CopyAction, when set, handles ⌘C / Edit ▸ Copy instead of Copy:
	// it reads the selection itself (Table.Selection), so a copy of many
	// rows need not list them on the main thread.
	CopyAction func()
	// Menu builds the context menu for the clicked row and column (-1 if none).
	Menu func(row int, column string) []MenuItem
	// HeaderMenu, if set, builds the menu of a right-click on a column's
	// title; nil or no items shows none.
	HeaderMenu func(column string) []MenuItem
	// OnHeaderClick receives a click on a sortable column's title
	// (TableColumn.Sortable); clicks on other titles are ignored, and
	// AppKit sends none after a column drag or resize.
	OnHeaderClick func(column string)
	RowHeight     float64
	// OnDoubleClick receives the double-clicked row.
	OnDoubleClick func(row int)
	// OnSelect receives the selected rows after the selection changes.
	OnSelect func(rows []int)
	// CellSelection selects cells (cellselect_darwin.go): a click picks
	// one, Shift-click and drag extend a rectangle, the arrow keys move
	// it. The rectangle's rows are the table's selected rows.
	CellSelection bool
	// RowHeader is the ID of the column whose clicks select whole rows in
	// a cell-selecting table (the row-number gutter).
	RowHeader string
	// OnReclick receives a plain single click on the row that was already
	// the only selected row. The selection does not change, so OnSelect
	// does not run.
	OnReclick func(row int)
	// AutoFit fits each column to its header and its first rows: when the
	// columns are set, on reloads, while the first rows arrive and after
	// the grid font changes. A column the user resizes keeps its width
	// until SetColumns or ResetColumnWidths. Fit bounds the measuring.
	AutoFit bool
	Fit     FitLimits
	// OnCommandScroll, if set, receives the scrolls made with Command held
	// instead of scrolling the table: dy is NSEvent's scrollingDeltaY, in
	// points when precise (a trackpad) and in lines otherwise (a mouse
	// wheel). The momentum after a trackpad swipe is dropped.
	OnCommandScroll func(dy float64, precise bool)
}

// Table is a view-based NSTableView for large virtual grids.
type Table struct {
	Scroll objc.ID
	View   objc.ID

	src  TableSource
	opts TableOptions

	// colIDs and colByID map the table's NSTableColumns to their
	// identifiers and back (rebuilt by SetColumns; the table retains them).
	colIDs  map[objc.ID]string
	colByID map[string]objc.ID
	// colDisplayIdx maps each NSTableColumn to its current display index
	// (rebuilt by SetColumns and tableViewColumnDidMove:) for O(1) horizontal
	// viewport checks on wide tables.
	colDisplayIdx map[objc.ID]int
	// visColStart..visColEnd is the materialized display-column window for
	// wide tables (len(cols) > wideColThreshold).
	visColStart, visColEnd int
	clearingCols           bool // SetColumns temporarily reports 0 rows
	syncingCols            bool // reentrancy guard for syncVisibleColumns

	// cells holds what each grid cell's text field last received, so reused
	// cells skip unchanged setters. A missing entry means unknown, so the
	// map may be cleared at any time.
	cells map[objc.ID]*gridCellState
	// rowH is the row height grid cells are laid out for.
	rowH float64

	// cols are the columns as last set; fit is the auto-fit state.
	cols []TableColumn
	// colIndex maps a column ID to its index in cols.
	colIndex map[string]int
	fit      tableFit

	// fontSize is the table's own cell font size (0: the grid font size).
	fontSize float64
	// family is the table's cell font family ("": the system's).
	family string

	// cellSel is the cell selection (CellSelection); rowSel tracks whole-row
	// visual selection (V); cellTracking is set while the table changes the
	// row selection for cellSel.
	cellSel      cellRange
	rowSel       rowRange
	cellTracking bool

	// headerMenu is the column-title menu (HeaderMenu; owned by View).
	headerMenu objc.ID
	// headerH0 is the header row's own height, before titles grew it (0:
	// not read yet).
	headerH0 float64
	// titleSize is the column-title size rescaleHeader last applied (0:
	// none yet).
	titleSize float64

	// lines draws the vertical grid lines (gridlines_darwin.go); linesKey
	// is what it last drew for.
	lines    objc.ID
	linesKey gridLinesKey
	// quietSelection mutes selection change notices while a reload clears
	// the selection, as reloadData does (reloadInPlace).
	quietSelection bool
	// reload is an in-place reload waiting for the next layout
	// (table_reload_darwin.go).
	reload pendingReload
}

// gridCellState is what a grid cell's text field was last given. Nil
// font/color and alignUnknown mean unknown (always applied). Comparing
// pointers is safe: the text field retains its font and color, so their
// addresses cannot be reused while recorded here.
type gridCellState struct {
	tf, font, color objc.ID
	fill            objc.ID // the fill last set (nil: none; fillUnknown: unknown)
	align           int64
	// rowH, textH and trailingPad are the row height, text height and
	// trailing inset the text field's frame was computed for (zero: not
	// laid out yet).
	rowH, textH, trailingPad float64
}

const (
	rowViewID          = "BQUIGridRow"
	recordRowViewID    = "BQUIRecordGridRow"
	gridCellID         = "BQUIGridCell"
	symbolCellID       = "BQUISymbolCell"
	defaultRowHeight   = 22.0
	defaultMaxColWidth = 100_000.0
	tableStylePlain    = int64(4)
	gridStyleNone      = uint64(0)
	boxCustom          = uint64(4)
	noTitle            = uint64(0)
	autoresizeWidth    = uint64(1 << 1)
	autoresizeMinY     = uint64(1 << 3)
	autoresizeMaxY     = uint64(1 << 5)
	columnNoAutoSize   = uint64(0)
	columnUniformSize  = uint64(1) // NSTableViewUniformColumnAutoresizingStyle
	italicFontMask     = uint64(1)
	boldFontMask       = uint64(2)
	alignUnknown       = int64(-1)
	// cellInset is the text field's leading and trailing inset in a cell.
	cellInset = 2.0
	// maxCellStates bounds Table.cells (entries of freed cells linger).
	maxCellStates = 8192
	// wideColThreshold activates horizontal column virtualization: tables
	// wider than this materialize only columns in the visible horizontal
	// window plus colOverscan on each side, avoiding thousands of offscreen
	// NSTableCellView / NSISEngine instances. The grid scrolls in step with
	// its events (it overrides scrollWheel:, so AppKit draws nothing ahead)
	// and syncVisibleColumns runs before each frame draws, so a small
	// overscan shows no blank cells (TestWideTableNoBlankColumnsWhileScrolling).
	// Every materialized column costs each row a vertical scroll brings in,
	// and a window that moves by a column at a time spreads a sideways
	// scroll's reloads over its frames: 8 and 2 made a 120-column grid
	// scroll down about a third slower and sideways in 50 ms hitches.
	wideColThreshold   = 48
	colOverscan        = 2
	colHysteresis      = 1
	initialVisibleCols = 32
)

var (
	gridFontSize = 12.0
	zebraRows    = true

	tables          objc.Registry[*Table]
	tableByView     objc.Registry[*Table]
	rowSeparators   objc.Registry[objc.ID] // row view → its separator (NSView.tag is read-only)
	tableController = objc.LazyClass("BQUITableController", "NSObject",
		[]string{"NSTableViewDataSource", "NSTableViewDelegate", "NSMenuDelegate"}, tableMethods)
	// gridTableClass is NSTableView with Go overrides. They call
	// NSTableView's implementation by name (objc.SendSuperOf): KVO can
	// isa-swizzle the view to a runtime subclass, and a super call that
	// starts from the dynamic class would re-enter the override.
	gridTableClass = objc.LazyClass("BQUIGridTableView", "NSTableView", nil, func() []objc.Method {
		return []objc.Method{
			// NSTableView refuses the focus while it has no columns, as a
			// results grid has from a run's start until its rows arrive; a
			// run focuses its grid then (Shell.focusAfterRun).
			{Sel: "acceptsFirstResponder", Fn: func(objc.ID, objc.SEL) bool { return true }},
			{Sel: "copy:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				if t, ok := tableByView.Get(self); ok && t.opts.CopyAction != nil {
					t.opts.CopyAction()
				} else if ok && t.opts.Copy != nil {
					if s := t.opts.Copy(t.SelectedRows()); s != "" {
						CopyToPasteboard(s)
					}
				}
			}},
			{Sel: "validateMenuItem:", Fn: func(self objc.ID, _ objc.SEL, item objc.ID) bool {
				if objc.Msg(item, "action") == objc.ID(objc.Sel("copy:")) {
					return objc.Send[int64](self, "numberOfSelectedRows") > 0
				}

				return true
			}},
			{Sel: "keyDown:", Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) {
				if t, ok := tableByView.Get(self); ok && t.cellKey(event) {
					return
				}

				objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableView"), cmd, event)
			}},
			{Sel: "selectAll:", Fn: func(self objc.ID, cmd objc.SEL, sender objc.ID) {
				if t, ok := tableByView.Get(self); ok {
					t.wholeRows()
				}

				objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableView"), cmd, sender)
			}},
			{Sel: "layout", Fn: func(self objc.ID, cmd objc.SEL) {
				if t, ok := tableByView.Get(self); ok {
					t.finishReload()
				}

				objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableView"), cmd)
			}},
			{Sel: "scrollWheel:", Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) {
				if t, ok := tableByView.Get(self); ok && t.commandScroll(objc.Send[uint64](event, "modifierFlags"),
					objc.Send[float64](event, "scrollingDeltaY"), objc.Send[bool](event, "hasPreciseScrollingDeltas"),
					objc.Send[uint64](event, "momentumPhase")) {
					return
				}

				objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableView"), cmd, event)
			}},
			{Sel: "mouseDown:", Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) {
				t, ok := tableByView.Get(self)
				if ok && t.cellMouseDown(event) {
					return
				}

				if !ok || t.opts.OnReclick == nil {
					objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableView"), cmd, event)

					return
				}

				before := t.soleSelectedRow()
				objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableView"), cmd, event) // AppKit tracks the click to mouse-up here

				if row := t.reclickedRow(before, event); row >= 0 {
					t.later(func() { t.opts.OnReclick(row) })
				}
			}},
		}
	})

	// The retained identifier NSStrings of row and cell views.
	rowViewNS, recordRowViewNS, cellRowViewNS, cellRecordRowViewNS, gridCellNS, symbolCellNS objc.ID
	// labelColor and secondaryColor are the retained system text colors.
	labelColor, secondaryColor objc.ID
	// textHeights caches a single-line label's height per grid font;
	// heightLabel is the label measuring them.
	textHeights = map[objc.ID]float64{}
	// spanAttrs caches retained {font, label color} dictionaries per font.
	spanAttrs   = map[objc.ID]objc.ID{}
	heightLabel objc.ID
	// boldFonts caches the retained bold version of a span font, released
	// with spanAttrs.
	boldFonts = map[objc.ID]objc.ID{}

	// fontSets holds the cell fonts per family and size (bounded by
	// maxFontSets).
	fontSets = map[fontKey]*fontSet{}
)

// maxFontSets bounds fontSets: the grid size plus each zoomed table's
// size, in each table's family. When full, every set is released and
// rebuilt on demand.
const (
	maxFontSets    = 32
	maxSpanAttrs   = 256
	maxBoldFonts   = 64
	maxTextHeights = 64
)

// maxSepWidths bounds fontSet.sepWidths (in practice one or two decimal
// separators).
const maxSepWidths = 16

// fontSet is the grid cell fonts of one family at one size, with retained
// {NSFont: font} attribute dictionaries for measuring text.
type fontSet struct {
	regular, italic, mono       objc.ID
	measureRegular, measureMono objc.ID
	// installed: the family was found (else these are the system fonts).
	installed bool
	// fixedDigits: the regular font's digits have one width.
	fixedDigits bool
	digitWidth  float64
	sepWidths   map[string]float64
}

// SetGridFontSize changes the cell font size of the tables without a size
// of their own (they must be reloaded afterwards).
func SetGridFontSize(size float64) {
	if size > 0 {
		gridFontSize = size
	}
}

// GridFontSize returns the current grid cell font size.
func GridFontSize() float64 { return gridFontSize }

// fontsAt returns the cell fonts of family ("" for the system's) for a
// regular font size (mono is one point smaller); see newGridFonts.
func fontsAt(family string, size float64) *fontSet {
	key := fontKey{family: family, size: size}
	if fs, ok := fontSets[key]; ok {
		return fs
	}

	if len(fontSets) >= maxFontSets {
		releaseFontSets()
	}

	fs := &fontSet{}

	objc.WithPool(func() {
		regular, italic, mono, installed := newGridFonts(family, size)
		fs.regular, fs.italic, fs.mono = objc.Retain(regular), objc.Retain(italic), objc.Retain(mono)
		fs.measureRegular, fs.measureMono = fontAttributes(fs.regular), fontAttributes(fs.mono)
		fs.installed = installed
		fs.fixedDigits = hasFixedDigits(fs.measureRegular)
		if fs.fixedDigits {
			fs.digitWidth = objc.Send[Size](objc.String("0"), "sizeWithAttributes:", fs.measureRegular).Width
		}
	})

	fontSets[key] = fs

	return fs
}

// releaseFontSets drops every cached font set and the caches keyed by
// their fonts. Text fields retain their own fonts, so cells keep drawing.
func releaseFontSets() {
	for _, fs := range fontSets {
		for _, f := range []objc.ID{fs.regular, fs.italic, fs.mono, fs.measureRegular, fs.measureMono} {
			objc.Release(f)
		}
	}

	clear(fontSets)
	clear(textHeights)
	releaseSpanAttrs()
	releaseBoldFonts()
}

func releaseSpanAttrs() {
	for _, a := range spanAttrs {
		objc.Release(a)
	}

	clear(spanAttrs)
}

func releaseBoldFonts() {
	for k, f := range boldFonts {
		objc.Release(f)
		objc.Release(k)
	}

	clear(boldFonts)
}

// attributed builds an attributed string from colored spans in one pass:
// one string with the font and label color, then one color attribute per
// run of colored text. It falls back to attributedPerSpan if NSString's
// length disagrees with the UTF-16 length counted in Go.
func attributed(spans []Span, font objc.ID) objc.ID {
	if font == objc.Nil {
		font, _, _ = gridFonts()
	}

	text, runs, length := spanRuns(spans)

	s := objc.String(text)
	if s == objc.Nil || objc.Send[uint64](s, "length") != length {
		return withBold(attributedPerSpan(spans, font), spans, font)
	}

	out := objc.MsgIDs(objc.Msg(objc.Cls("NSMutableAttributedString"), "alloc"),
		"initWithString:attributes:", s, spanAttributes(font))

	_, colorKey := attributeKeys()
	for _, r := range runs {
		objc.Msg(out, "addAttribute:value:range:", colorKey, r.color, r.rng)
	}

	return withBold(objc.Msg(out, "autorelease"), spans, font)
}

// withBold sets the bold version of font on the spans marked Bold in the
// mutable attributed string s, at the offsets spanRuns gives the spans. A
// range past the end of s (the per-span fallback may count differently)
// is skipped.
func withBold(s objc.ID, spans []Span, font objc.ID) objc.ID {
	if s == objc.Nil {
		return s
	}

	var (
		at, length uint64
		bold       objc.ID
	)

	for _, sp := range spans {
		_, n := cleanSpanText(sp.Text)
		if n == 0 {
			continue
		}

		if sp.Bold {
			if bold == objc.Nil {
				bold, length = boldFont(font), objc.Send[uint64](s, "length")
			}

			if at+n <= length {
				fontKey, _ := attributeKeys()
				objc.Msg(s, "addAttribute:value:range:", fontKey, bold, nsRange{Location: at, Length: n})
			}
		}

		at += n
	}

	return s
}

// boldFont returns the cached bold version of font (font itself when the
// family has no bold face). Both key and value are retained while cached.
func boldFont(font objc.ID) objc.ID {
	if font == objc.Nil {
		return objc.Nil
	}

	if f, ok := boldFonts[font]; ok {
		return f
	}

	if len(boldFonts) >= maxBoldFonts {
		releaseBoldFonts()
	}

	fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")

	f := objc.Msg(fm, "convertFont:toHaveTrait:", font, boldFontMask)
	if f == objc.Nil {
		f = font
	}

	objc.Retain(font)
	f = objc.Retain(f)
	boldFonts[font] = f

	return f
}

// colorRun is a run of text in one color, as a UTF-16 range.
type colorRun struct {
	color objc.ID
	rng   nsRange
}

// spanRuns concatenates the spans' text as attributedPerSpan shows it
// (cleanSpanText: invalid bytes, NULs and byte order marks shown as
// U+FFFD, empty spans skipped) and returns the runs of non-nil colors,
// adjacent equal colors merged, with the text's UTF-16 length.
func spanRuns(spans []Span) (text string, runs []colorRun, length uint64) {
	var b strings.Builder

	for _, sp := range spans {
		t, n := cleanSpanText(sp.Text)
		if n == 0 {
			continue
		}

		b.WriteString(t)

		if sp.Color != objc.Nil {
			if k := len(runs) - 1; k >= 0 && runs[k].color == sp.Color && runs[k].rng.Location+runs[k].rng.Length == length {
				runs[k].rng.Length += n
			} else {
				runs = append(runs, colorRun{color: sp.Color, rng: nsRange{Location: length, Length: n}})
			}
		}

		length += n
	}

	return b.String(), runs, length
}

// spanExtra is a span's background, tooltip or link over its UTF-16 range.
type spanExtra struct {
	rng        nsRange
	background objc.ID
	toolTip    string
	link       string
}

// spanExtras returns the ranges of the spans that set a Background,
// ToolTip or Link, at the offsets spanRuns gives the same spans.
func spanExtras(spans []Span) []spanExtra {
	var (
		out []spanExtra
		at  uint64
	)

	for _, sp := range spans {
		_, n := cleanSpanText(sp.Text)
		if n == 0 {
			continue
		}

		if sp.Background != objc.Nil || sp.ToolTip != "" || sp.Link != "" {
			out = append(out, spanExtra{rng: nsRange{Location: at, Length: n}, background: sp.Background, toolTip: sp.ToolTip, link: sp.Link})
		}

		at += n
	}

	return out
}

// spanAttributes returns the cached {font, label color} attributes for
// font (released when the grid or UI font size changes).
func spanAttributes(font objc.ID) objc.ID {
	if a, ok := spanAttrs[font]; ok {
		return a
	}

	if len(spanAttrs) >= maxSpanAttrs {
		releaseSpanAttrs()
	}

	fontKey, colorKey := attributeKeys()
	a := objc.Retain(objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObjects:forKeys:",
		objc.Array(font, textColor(false)), objc.Array(fontKey, colorKey)))
	spanAttrs[font] = a

	return a
}

// attributedPerSpan builds an attributed string span by span.
func attributedPerSpan(spans []Span, font objc.ID) objc.ID {
	fontKey, colorKey := attributeKeys()
	out := objc.Msg(objc.Msg(objc.Cls("NSMutableAttributedString"), "alloc"), "init")

	objc.WithPool(func() {
		label := SystemColor("labelColor")
		byColor := make(map[objc.ID]objc.ID, 8)

		for _, sp := range spans {
			t, n := cleanSpanText(sp.Text) // the text and offsets spanRuns gives
			if n == 0 {
				continue
			}

			s := objc.String(t)
			if s == objc.Nil {
				continue
			}

			color := sp.Color
			if color == objc.Nil {
				color = label
			}

			attrs, ok := byColor[color]
			if !ok {
				attrs = objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObjects:forKeys:",
					objc.Array(font, color), objc.Array(fontKey, colorKey))
				byColor[color] = attrs
			}

			piece := objc.Msg(objc.Msg(objc.Cls("NSAttributedString"), "alloc"), "initWithString:attributes:", s, attrs)
			if piece != objc.Nil {
				objc.Msg(out, "appendAttributedString:", piece)
				objc.Release(piece)
			}
		}
	})

	return objc.Msg(out, "autorelease")
}

var fontAttr, colorAttr objc.ID

func attributeKeys() (font, color objc.ID) {
	if fontAttr == objc.Nil {
		fontAttr = objc.Retain(constant("NSFontAttributeName", "NSFont"))
		colorAttr = objc.Retain(constant("NSForegroundColorAttributeName", "NSColor"))
	}

	return fontAttr, colorAttr
}

// MeasureGridTextWidth returns the rendered single-line width of text using
// the grid's regular or mono font.
func MeasureGridTextWidth(text string, mono bool) float64 {
	return measureAt("", gridFontSize, text, mono)
}

// measureAt measures text in the regular or mono cell font of family at
// size.
func measureAt(family string, size float64, text string, mono bool) float64 {
	if text == "" {
		return 0
	}

	var w float64

	objc.WithPool(func() {
		fs := fontsAt(family, size)

		attrs := fs.measureRegular
		if mono {
			attrs = fs.measureMono
		}

		if attrs == objc.Nil {
			return
		}

		s := nsString(text)
		if s == objc.Nil {
			return
		}

		w = objc.Send[Size](s, "sizeWithAttributes:", attrs).Width
	})

	return w
}

// gridFonts returns the cell fonts at the grid font size.
func gridFonts() (regular, italic, mono objc.ID) {
	fs := fontsAt("", gridFontSize)

	return fs.regular, fs.italic, fs.mono
}

// fontAttributes returns a retained {NSFont: font} dictionary (nil for a nil
// font).
func fontAttributes(font objc.ID) objc.ID {
	if font == objc.Nil {
		return objc.Nil
	}

	fontKey, _ := attributeKeys()

	return objc.Retain(objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", font, fontKey))
}

func tableMethods() []objc.Method {
	get := tables.Get

	return []objc.Method{
		{Sel: "numberOfRowsInTableView:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) int64 {
			defer enterDelegate()()

			if t, ok := get(self); ok && !t.clearingCols {
				return int64(t.src.NumberOfRows())
			}

			return 0
		}},
		{Sel: "tableView:didClickTableColumn:", Fn: func(self objc.ID, _ objc.SEL, _, col objc.ID) {
			defer enterDelegate()()

			if t, ok := get(self); ok {
				t.headerClicked(col)
			}
		}},
		{Sel: "tableView:viewForTableColumn:row:", Fn: func(self objc.ID, _ objc.SEL, tv, col objc.ID, row int64) objc.ID {
			defer enterDelegate()()

			if t, ok := get(self); ok {
				return t.cellView(tv, col, int(row))
			}

			return objc.Nil
		}},
		{Sel: "tableView:rowViewForRow:", Fn: func(self objc.ID, _ objc.SEL, tv objc.ID, row int64) objc.ID {
			defer enterDelegate()()

			t, ok := get(self)
			if !ok {
				return objc.Nil
			}

			return t.rowView(tv, int(row))
		}},
		{Sel: "menuNeedsUpdate:", Fn: func(self objc.ID, _ objc.SEL, menu objc.ID) {
			defer enterDelegate()()

			if t, ok := get(self); ok {
				t.rebuildMenu(menu)
			}
		}},
		{Sel: "tableView:didAddRowView:forRow:", Fn: func(_ objc.ID, _ objc.SEL, _, rowView objc.ID, _ int64) {
			defer enterDelegate()()

			syncRowFills(rowView) // reused cells follow the row's selection
		}},
		{Sel: "tableViewColumnDidResize:", Fn: func(self objc.ID, _ objc.SEL, notif objc.ID) {
			defer enterDelegate()()

			if t, ok := get(self); ok {
				t.handleColumnResize(notif)
			}
		}},
		{Sel: "tableViewColumnDidMove:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			defer enterDelegate()()

			if t, ok := get(self); ok {
				t.rebuildDisplayIndex()
				t.syncVisibleColumns(true)
				t.redrawRecordRows(false)
				t.redrawGridLines()
			}
		}},
		{Sel: "tableViewSelectionDidChange:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			defer enterDelegate()()

			if t, ok := get(self); ok {
				t.selectionDidChange()
			}
		}},
	}
}

// later runs fn on the next turn of the main loop if t's view still
// exists then (see Outline.later).
func (t *Table) later(fn func()) {
	objc.Main(func() {
		if got, ok := tableByView.Get(t.View); ok && got == t {
			fn()
		}
	})
}

// SetZebraRows applies native alternating backgrounds to existing and future
// grids and to outlines that opt in. Call on the main thread.
func SetZebraRows(enabled bool) {
	if zebraRows == enabled {
		return
	}

	zebraRows = enabled
	for _, t := range tableByView.Values() {
		objc.Msg(t.View, "setUsesAlternatingRowBackgroundColors:", enabled)
		t.redrawRecordRows(true)
	}

	for _, o := range outlines.Values() {
		if o.opts.Alternating {
			objc.Msg(o.View, "setUsesAlternatingRowBackgroundColors:", enabled)
		}
	}
}

// NewTable creates an empty grid table.
func NewTable(src TableSource, opts TableOptions) *Table {
	t := &Table{src: src, opts: opts}
	t.View = objc.Msg(objc.Msg(gridTableClass(), "alloc"), "init")
	tableByView.Bind(t.View, t)

	h := opts.RowHeight
	if h <= 0 {
		h = defaultRowHeight
	}

	t.rowH = h

	objc.Msg(t.View, "setStyle:", tableStylePlain)
	objc.Msg(t.View, "setRowHeight:", h)
	objc.Msg(t.View, "setGridStyleMask:", gridStyleNone) // the lines view draws them
	objc.Msg(t.View, "setUsesAlternatingRowBackgroundColors:", zebraRows)
	objc.Msg(t.View, "setAllowsMultipleSelection:", true)
	objc.Msg(t.View, "setAllowsColumnReordering:", true)
	objc.Msg(t.View, "setAllowsColumnSelection:", false) // a title click sorts, never selects
	objc.Msg(t.View, "setAllowsColumnResizing:", true)
	objc.Msg(t.View, "setColumnAutoresizingStyle:", columnNoAutoSize)

	// The view keeps its controller (data source and delegate are weak).
	ctl := objc.Msg(objc.Msg(tableController(), "alloc"), "init")
	tables.Bind(ctl, t)
	objc.Msg(t.View, "setDataSource:", ctl)
	objc.Msg(t.View, "setDelegate:", objc.Own(t.View, ctl))

	if opts.Menu != nil {
		menu := newMenu("")
		objc.Msg(menu, "setDelegate:", ctl)
		objc.Msg(t.View, "setMenu:", menu)
		objc.Release(menu)
	}

	if opts.HeaderMenu != nil || opts.AutoFit {
		t.installHeader()
	}

	if opts.OnDoubleClick != nil {
		fn := opts.OnDoubleClick
		objc.Msg(t.View, "setTarget:", objc.TargetFor(t.View, func(objc.ID) {
			if row := objc.Send[int64](t.View, "clickedRow"); row >= 0 {
				fn(int(row))
			}
		}))
		objc.Msg(t.View, "setDoubleAction:", objc.Sel(objc.ActionSelector))
	}

	// The scroll view keeps the table view; the caller's view tree keeps
	// the scroll view (see the package doc on ownership).
	t.Scroll, t.lines = newGridScroll()
	objc.Msg(t.Scroll, "setDocumentView:", t.View)
	objc.Release(t.View)
	objc.Msg(t.Scroll, "setHasVerticalScroller:", true)
	objc.Msg(t.Scroll, "setHasHorizontalScroller:", true)
	objc.Msg(t.Scroll, "setAutohidesScrollers:", true)
	keepScrollersOutOfKeyLoop(t.Scroll)
	OnScrollChange(t.Scroll, func() {
		t.syncVisibleColumns(false)
		t.syncGridLines()
	})

	return t
}

// keepScrollersOutOfKeyLoop stops a table's scrollers from taking keyboard
// focus. From macOS 26 a visible scroller follows the table in the window's
// Tab loop, so Tab out of the grid landed on the scroller rather than on the
// next field. Rows are moved with the arrow keys, so nothing needs scroller
// focus.
func keepScrollersOutOfKeyLoop(scroll objc.ID) {
	for _, sel := range []string{"verticalScroller", "horizontalScroller"} {
		if s := objc.Msg(scroll, sel); s != objc.Nil {
			objc.Msg(s, "setRefusesFirstResponder:", true)
		}
	}
}

// SetColumns replaces all columns.
func (t *Table) SetColumns(cols []TableColumn) {
	checkReentrancy("table set columns")
	t.cellSel = cellRange{}
	t.reload.pending = false // the rows are dropped or refilled for the new columns

	oldCols := objc.Msg(objc.Msg(t.View, "tableColumns"), "copy")
	defer objc.Release(oldCols)

	oldItems := objc.ArrayItems(oldCols)
	hadRows := t.Rows() > 0

	// Drop all live row and cell views in one O(1) reload before removing
	// columns; removing columns while rows exist is O(rows * cols^2) in
	// AppKit because each removeTableColumn: shifts every row view's cells.
	if len(oldItems) > 0 && hadRows {
		t.clearingCols = true
		objc.Msg(t.View, "reloadData")
		t.clearingCols = false
	}

	objc.WithPool(func() {
		for _, oldCol := range slices.Backward(oldItems) {
			objc.Msg(t.View, "removeTableColumn:", oldCol)
		}
	})

	clear(t.cells)

	t.colIDs = make(map[objc.ID]string, len(cols))
	t.colByID = make(map[string]objc.ID, len(cols))
	t.colDisplayIdx = make(map[objc.ID]int, len(cols))
	t.cols = append(t.cols[:0], cols...)
	t.colIndex = make(map[string]int, len(cols))
	t.visColStart, t.visColEnd = 0, 0

	for i, c := range cols {
		t.colIndex[c.ID] = i
	}
	clear(t.fit.manual)

	var fitted map[string]float64
	if t.opts.AutoFit {
		if len(cols) > 0 {
			fitted = t.preFitWidths(cols)
		} else {
			t.fit.rows, t.fit.cols, t.fit.font = 0, 0, t.fontKey()
		}
	}

	objc.WithPool(func() {
		for i, c := range cols {
			t.addColumn(i, c, fitted[c.ID])
		}
	})

	t.setFillColumns(cols)

	if hadRows && len(cols) > 0 && t.src.NumberOfRows() > 0 {
		objc.Msg(t.View, "noteNumberOfRowsChanged")
	}

	t.redrawGridLines()
}

// setFillColumns lets the Fill columns, and only them, take the table's
// spare width (TableColumn.Fill); without one the columns keep their widths.
func (t *Table) setFillColumns(cols []TableColumn) {
	style := columnNoAutoSize
	for _, c := range cols {
		if c.Fill {
			style = columnUniformSize
		}
	}

	objc.Msg(t.View, "setColumnAutoresizingStyle:", style)

	if style == columnNoAutoSize {
		return
	}

	for _, c := range cols {
		mask := columnResizeUserMask
		if c.Fill {
			mask |= columnResizeAutoMask
		}

		objc.Msg(t.colByID[c.ID], "setResizingMask:", mask)
	}
}

func (t *Table) addColumn(idx int, c TableColumn, fittedW float64) {
	col := objc.Msg(objc.Msg(objc.Cls("NSTableColumn"), "alloc"), "initWithIdentifier:", nsString(c.ID))
	t.colIDs[col] = c.ID
	t.colByID[c.ID] = col
	t.colDisplayIdx[col] = idx

	header := objc.Msg(col, "headerCell")
	objc.Msg(header, "setStringValue:", nsString(c.Title))
	fitHeaderCell(header, c.Italic, t.TitleFontSize())
	objc.Msg(header, "setAlignment:", c.Align.textAlignment(textAlignmentNatural))

	if c.ToolTip != "" {
		objc.Msg(col, "setHeaderToolTip:", nsString(c.ToolTip))
	}

	if c.MinWidth > 0 {
		objc.Msg(col, "setMinWidth:", c.MinWidth)
	}

	w := c.Width
	if fittedW > 0 {
		w = fittedW
	}

	switch {
	case c.MaxWidth > 0:
		objc.Msg(col, "setMaxWidth:", max(c.MaxWidth, w))
	case w > 0:
		objc.Msg(col, "setMaxWidth:", max(w, defaultMaxColWidth))
	}

	if w > 0 {
		objc.Msg(col, "setWidth:", w)
	}

	objc.Msg(t.View, "addTableColumn:", col)
	objc.Release(col)
}

// SetColumnWidth resizes an existing column by identifier, expanding its
// maxWidth if needed so AppKit does not clamp wide columns.
func (t *Table) SetColumnWidth(id string, width float64) {
	checkReentrancy("table set column width")

	if t == nil || t.View == objc.Nil || width <= 0 {
		return
	}

	col, ok := t.colByID[id]
	if !ok {
		i := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(id))
		if i < 0 {
			return
		}

		col = objc.Msg(objc.Msg(t.View, "tableColumns"), "objectAtIndex:", uint64(i))
	}

	if maxW := objc.Send[float64](col, "maxWidth"); width > maxW {
		objc.Msg(col, "setMaxWidth:", width)
	}

	objc.Msg(col, "setWidth:", width)
}

// SetColumnAlign aligns an existing column's title, and redraws the
// header when it changes (cells follow their CellText.Align on reload).
func (t *Table) SetColumnAlign(id string, a CellAlign) {
	col, ok := t.colByID[id]
	if !ok {
		return
	}

	if i, ok := t.colIndex[id]; ok {
		t.cols[i].Align = a
	}

	cell := objc.Msg(col, "headerCell")
	if align := a.textAlignment(textAlignmentNatural); objc.Send[int64](cell, "alignment") != align {
		objc.Msg(cell, "setAlignment:", align)

		if header := objc.Msg(t.View, "headerView"); header != objc.Nil {
			objc.Msg(header, "setNeedsDisplay:", true)
		}
	}
}

// SetColumnHidden hides or shows an existing column by identifier.
func (t *Table) SetColumnHidden(id string, hidden bool) {
	if t == nil || t.View == objc.Nil {
		return
	}

	col, ok := t.colByID[id]
	if !ok {
		return
	}

	if objc.Send[bool](col, "isHidden") != hidden {
		objc.Msg(col, "setHidden:", hidden)
	}
}

// ColumnHidden reports whether column id is hidden (or missing).
func (t *Table) ColumnHidden(id string) bool {
	if t == nil || t.View == objc.Nil {
		return true
	}

	col, ok := t.colByID[id]
	if !ok {
		return true
	}

	return objc.Send[bool](col, "isHidden")
}

// SetColumnToolTip changes an existing column's title tooltip ("" for
// none).
func (t *Table) SetColumnToolTip(id, tip string) {
	col, ok := t.colByID[id]
	if !ok {
		return
	}

	i, ok := t.colIndex[id]
	if !ok || t.cols[i].ToolTip == tip {
		return
	}

	t.cols[i].ToolTip = tip
	objc.Msg(col, "setHeaderToolTip:", stringOrNil(tip))
}

// ColumnToolTip is column id's title tooltip, as AppKit holds it (tests
// and smoke).
func (t *Table) ColumnToolTip(id string) string {
	col, ok := t.colByID[id]
	if !ok {
		return ""
	}

	return objc.GoString(objc.Msg(col, "headerToolTip"))
}

// SetColumnItalic sets an existing column's title in italics or upright,
// and redraws the header when that changes.
func (t *Table) SetColumnItalic(id string, italic bool) {
	col, ok := t.colByID[id]
	if !ok {
		return
	}

	i, ok := t.colIndex[id]
	if !ok || t.cols[i].Italic == italic {
		return
	}

	t.cols[i].Italic = italic
	setHeaderFont(objc.Msg(col, "headerCell"), italic, t.TitleFontSize())

	if header := objc.Msg(t.View, "headerView"); header != objc.Nil {
		objc.Msg(header, "setNeedsDisplay:", true)
	}
}

// SetColumnTitle changes an existing column's title, keeping its italics
// and alignment, and redraws the header when it changes. Auto-fit
// measures the new title on its next fit (Redraw or Reload queue one).
func (t *Table) SetColumnTitle(id, title string) {
	col, ok := t.colByID[id]
	if !ok {
		return
	}

	i, ok := t.colIndex[id]
	if !ok || t.cols[i].Title == title {
		return
	}

	t.cols[i].Title = title
	cell := objc.Msg(col, "headerCell")
	objc.Msg(cell, "setStringValue:", nsString(title))
	fitHeaderCell(cell, t.cols[i].Italic, t.TitleFontSize())

	if header := objc.Msg(t.View, "headerView"); header != objc.Nil {
		objc.Msg(header, "setNeedsDisplay:", true)
	}
}

// ColumnTitle is the title column id's header cell shows (tests and
// smoke checks; "" for an unknown column).
func (t *Table) ColumnTitle(id string) string {
	col, ok := t.colByID[id]
	if !ok {
		return ""
	}

	var title string

	objc.WithPool(func() { title = objc.GoString(objc.Msg(objc.Msg(col, "headerCell"), "stringValue")) })

	return title
}

// titleItalic reports whether column id's title is set in italics.
func (t *Table) titleItalic(id string) bool {
	i, ok := t.colIndex[id]

	return ok && t.cols[i].Italic
}

// ColumnItalic reports whether a column's title, as its header cell holds
// it, is in an italic font (tests and smoke checks); false for an unknown
// column or an empty title.
func (t *Table) ColumnItalic(id string) bool {
	col, ok := t.colByID[id]
	if !ok {
		return false
	}

	var italic bool

	objc.WithPool(func() {
		s := objc.Msg(objc.Msg(col, "headerCell"), "attributedStringValue")
		if objc.Send[uint64](s, "length") == 0 {
			return
		}

		fontKey, _ := attributeKeys()

		font := objc.Msg(s, "attribute:atIndex:effectiveRange:", fontKey, uint64(0), objc.Nil)
		if font == objc.Nil {
			return
		}

		fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")
		italic = objc.Send[uint64](fm, "traitsOfFont:", font)&italicFontMask != 0
	})

	return italic
}

// ColumnAlign returns the NSTextAlignment of a column's title (tests and
// smoke checks); -1 for an unknown column.
func (t *Table) ColumnAlign(id string) int64 {
	col, ok := t.colByID[id]
	if !ok {
		return -1
	}

	return objc.Send[int64](objc.Msg(col, "headerCell"), "alignment")
}

// columnID returns the identifier of one of the table's columns.
func (t *Table) columnID(col objc.ID) string {
	if id, ok := t.colIDs[col]; ok {
		return id
	}

	return objc.GoString(objc.Msg(col, "identifier"))
}

// identifierString returns the retained NSString for s cached in *p.
func identifierString(p *objc.ID, s string) objc.ID {
	if *p == objc.Nil {
		*p = objc.Retain(nsString(s))
	}

	return *p
}

// Reload reloads everything.
func (t *Table) Reload() {
	checkReentrancy("table reload")
	t.reloadView()
	t.queueFit()
}

func (t *Table) reloadView() {
	oldStart, oldEnd := t.visColStart, t.visColEnd
	if t.virtualCols() {
		_, _, t.visColStart, t.visColEnd = t.targetVisibleCols()
	}

	if !t.reloadInPlace(oldStart, oldEnd) {
		t.reload.pending = false
		objc.Msg(t.View, "reloadData")
	}
}

// Redraw reloads every cell after a change in how cells look, not in
// which rows there are (a column's format or colour scale), and keeps the
// selected rows that still exist: reloadData alone drops the selection.
func (t *Table) Redraw() {
	sel := objc.Msg(objc.Msg(t.View, "selectedRowIndexes"), "mutableCopy") // +1
	defer objc.Release(sel)

	t.Reload()

	if objc.Send[uint64](sel, "count") == 0 {
		return
	}

	n := uint64(t.Rows()) //nolint:gosec // a row count is not negative
	objc.Msg(sel, "removeIndexesInRange:", nsRange{Location: n, Length: nsNotFound - n})
	objc.Msg(t.View, "selectRowIndexes:byExtendingSelection:", sel, false)
}

// NoteRowsChanged tells the table the row count changed (keeps scrolling).
func (t *Table) NoteRowsChanged() {
	checkReentrancy("table rows changed")
	objc.Msg(t.View, "noteNumberOfRowsChanged")
	t.noteRowsForFit()
}

// NoteRowsAppended tells the table rows were added at the end (a page
// loaded while the user scrolls). Unlike NoteRowsChanged it never refits
// the columns, so they do not move under the user; the next Reload does.
func (t *Table) NoteRowsAppended() {
	checkReentrancy("table rows appended")
	objc.Msg(t.View, "noteNumberOfRowsChanged")
}

// Rows returns the number of rows the table currently shows.
func (t *Table) Rows() int { return int(objc.Send[int64](t.View, "numberOfRows")) }

// ScrollToTop scrolls to the first row.
func (t *Table) ScrollToTop() {
	if t.Rows() > 0 {
		objc.Msg(t.View, "scrollRowToVisible:", int64(0))
	}
}

// ColumnIDs returns the column identifiers in display order.
func (t *Table) ColumnIDs() []string {
	cols := objc.Msg(t.View, "tableColumns")
	ids := make([]string, objc.Send[uint64](cols, "count"))

	for i := range ids {
		ids[i] = t.columnID(objc.Msg(cols, "objectAtIndex:", uint64(i)))
	}

	return ids
}

// ClickedColumn returns the identifier of the last clicked column ("" if none).
func (t *Table) ClickedColumn() string {
	i := objc.Send[int64](t.View, "clickedColumn")
	if i < 0 {
		return ""
	}

	return t.columnID(objc.Msg(objc.Msg(t.View, "tableColumns"), "objectAtIndex:", uint64(i)))
}

// ScrollToColumn scrolls horizontally so the column is visible.
func (t *Table) ScrollToColumn(id string) {
	if i := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(id)); i >= 0 {
		objc.Msg(t.View, "scrollColumnToVisible:", i)
		t.syncVisibleColumns(false)
	}
}

// soleSelectedRow returns the selected row when exactly one is, else -1.
func (t *Table) soleSelectedRow() int {
	if objc.Send[int64](t.View, "numberOfSelectedRows") != 1 {
		return -1
	}

	return int(objc.Send[int64](t.View, "selectedRow"))
}

// reclickedRow returns the row a mouse-down event clicked when it was a
// plain single click on before, the row that was the only selected one
// before the click and still is; else -1.
func (t *Table) reclickedRow(before int, event objc.ID) int {
	const mods = ModShift | ModControl | ModOption | ModCommand

	if before < 0 || objc.Send[int64](event, "clickCount") != 1 || objc.Send[uint64](event, "modifierFlags")&mods != 0 {
		return -1
	}

	at := objc.Send[Point](t.View, "convertPoint:fromView:", objc.Send[Point](event, "locationInWindow"), objc.Nil)
	if int(objc.Send[int64](t.View, "rowAtPoint:", at)) != before || t.soleSelectedRow() != before {
		return -1
	}

	return before
}

// FirstSelectedRow returns the lowest selected row index, or (0, false) when
// no row is selected. It reads selectedRowIndexes.firstIndex in O(1) without
// enumerating the index set.
func (t *Table) FirstSelectedRow() (int, bool) {
	if t == nil || t.View == objc.Nil {
		return 0, false
	}

	set := objc.Msg(t.View, "selectedRowIndexes")
	if set == objc.Nil {
		return 0, false
	}

	idx := objc.Send[uint64](set, "firstIndex")
	if idx == nsNotFound || idx == ^uint64(0) {
		return 0, false
	}

	return int(idx), true //nolint:gosec // row index fits in int
}

// SelectedRows returns the selected row indexes, ascending.
func (t *Table) SelectedRows() []int {
	set := objc.Msg(t.View, "selectedRowIndexes")

	var out []int

	for i := objc.Send[uint64](set, "firstIndex"); i != nsNotFound; i = objc.Send[uint64](set, "indexGreaterThanIndex:", i) {
		out = append(out, int(i)) //nolint:gosec // row indexes fit in int
	}

	return out
}

// DeselectAll clears the selection.
func (t *Table) DeselectAll() {
	checkReentrancy("table deselect")
	t.cellSel = cellRange{}
	objc.Msg(t.View, "deselectAll:", objc.Nil)
}

// SelectRows selects rows [from, to].
func (t *Table) SelectRows(from, to int) {
	checkReentrancy("table select")

	if from < 0 || to < from {
		return
	}

	if !t.cellTracking {
		t.wholeRows()
	}

	set := objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:",
		nsRange{Location: uint64(from), Length: uint64(to - from + 1)}) //nolint:gosec // checked non-negative
	objc.Msg(t.View, "selectRowIndexes:byExtendingSelection:", set, false)
}

// SeparatorGeometry reports, for the row view currently displaying row, the
// separator's frame and whether it is visible (smoke checks).
func (t *Table) SeparatorGeometry(row int) (rowView, separator Rect, visible bool) {
	rv := objc.Msg(t.View, "rowViewAtRow:makeIfNecessary:", int64(row), true)
	if rv == objc.Nil {
		return Rect{}, Rect{}, false
	}

	sep, ok := rowSeparators.Get(rv)
	if !ok {
		return objc.Send[Rect](rv, "bounds"), Rect{}, false
	}

	return objc.Send[Rect](rv, "bounds"), objc.Send[Rect](sep, "frame"), !objc.Send[bool](sep, "isHidden")
}

// VisibleText returns the cell text at (row, column) as the table shows it
// (smoke checks).
func (t *Table) VisibleText(row int, column string) CellText { return t.src.CellText(row, column) }

const nsNotFound = uint64(1<<63 - 1)

// nsRange is NSRange; objc defines it next to the code that sends it.
type nsRange = objc.Range

func (t *Table) rowView(tv objc.ID, row int) objc.ID {
	rowID, class := t.rowViewClass()

	rv := objc.MsgIDs(tv, "makeViewWithIdentifier:owner:", rowID, objc.Nil)
	if rv == objc.Nil {
		// Create the row view at its final height so autoresizing never
		// moves the separator, and put the separator on the bottom edge in
		// the view's own coordinate system.
		const width = 100.0

		h := objc.Send[float64](tv, "rowHeight")
		rv = objc.Msg(objc.Msg(class, "alloc"), "initWithFrame:", MakeRect(0, 0, width, h))
		objc.Msg(rv, "setIdentifier:", rowID)

		y, mask := 0.0, autoresizeWidth|autoresizeMaxY
		if objc.Send[bool](rv, "isFlipped") {
			y, mask = h-1, autoresizeWidth|autoresizeMinY
		}

		// A custom box keeps its exact 1pt frame (the separator box style
		// forces 4pt and centers its line) and its dynamic fill color follows
		// light/dark appearance.
		sep := objc.Msg(objc.Msg(objc.Cls("NSBox"), "alloc"), "initWithFrame:", MakeRect(0, y, width, 1))
		objc.Msg(sep, "setBoxType:", boxCustom)
		objc.Msg(sep, "setTitlePosition:", noTitle)
		objc.Msg(sep, "setBorderWidth:", 0.0)
		objc.Msg(sep, "setFillColor:", objc.Msg(objc.Cls("NSColor"), "separatorColor"))
		objc.Msg(sep, "setFrame:", MakeRect(0, y, width, 1))
		objc.Msg(sep, "setAutoresizingMask:", mask)
		objc.Msg(rv, "addSubview:", sep)
		objc.Release(sep)
		rowSeparators.Bind(rv, sep)
		objc.Msg(rv, "autorelease")
	}

	t.prepareRowView(rv, row)

	return rv
}

// prepareRowView shows row's separator and record state in rv.
func (t *Table) prepareRowView(rv objc.ID, row int) {
	if sep, ok := rowSeparators.Get(rv); ok {
		objc.MsgBool(sep, "setHidden:", !t.src.RowSeparator(row))
	}

	if rs, ok := t.recordSource(); ok {
		t.recordRowView(rv, rs, row)
	}
}

// rebuildMenu refills the context menu; removing the old items frees
// their targets.
func (t *Table) rebuildMenu(menu objc.ID) {
	objc.Msg(menu, "removeAllItems")

	row := int(objc.Send[int64](t.View, "clickedRow"))
	colIdx := objc.Send[int64](t.View, "clickedColumn")
	col := ""

	if colIdx >= 0 {
		col = t.columnID(objc.Msg(objc.Msg(t.View, "tableColumns"), "objectAtIndex:", uint64(colIdx)))
	}

	for _, it := range t.opts.Menu(row, col) {
		addItem(menu, it)
	}
}

// cellViewAsks counts the table's requests for cell views, offscreen
// columns included (tests).
var cellViewAsks int

func (t *Table) cellView(tv, col objc.ID, row int) objc.ID {
	cellViewAsks++

	if col == objc.Nil || t.skipOffscreenColumn(col) {
		return objc.Nil
	}

	c := t.src.CellText(row, t.columnID(col))
	if c.Symbol != "" {
		return symbolCell(tv, c)
	}
	if c.Badge != "" {
		return t.badgeTextCell(tv, c)
	}
	if c.Pill != objc.Nil {
		return t.pillCell(tv, c)
	}

	return t.gridCellCol(tv, col, &c, row)
}

func (t *Table) handleColumnResize(notif objc.ID) {
	t.onColumnDidResize(notif)
	t.redrawRecordRows(false)
	t.redrawGridLines()

	if !t.fit.applying {
		t.syncVisibleColumns(false)
	}
}

func (t *Table) gridCell(tv objc.ID, c CellText, row int) objc.ID {
	return t.gridCellCol(tv, objc.Nil, &c, row)
}

func (t *Table) gridCellCol(tv, col objc.ID, c *CellText, row int) objc.ID {
	cellID := identifierString(&gridCellNS, gridCellID)

	cell := objc.MsgIDs(tv, "makeViewWithIdentifier:owner:", cellID, objc.Nil)
	isNew := cell == objc.Nil

	if isNew {
		cell = newGridCell(cellID, t.rowH)
	}

	t.fillGridCellCol(cell, isNew, c, col)

	if c.Fill != objc.Nil {
		// The row view may not show the selection yet: ask the table.
		if f, ok := cellFills.Get(cell); ok {
			showCellFill(f, objc.SendBoolInt(tv, "isRowSelected:", int64(row)))
		}
	}

	return cell
}

// fillGridCell shows c in a grid cell, sending only the setters whose value
// changed since the cell was last filled. isNew marks a cell just made by
// newGridCell, whose address may be that of a freed cell still recorded.
func (t *Table) fillGridCell(cell objc.ID, isNew bool, c CellText) {
	t.fillGridCellCol(cell, isNew, &c, objc.Nil)
}

func (t *Table) fillGridCellCol(cell objc.ID, isNew bool, c *CellText, col objc.ID) {
	st := t.cells[cell]
	if isNew || st == nil {
		if t.cells == nil || len(t.cells) >= maxCellStates {
			t.cells = make(map[objc.ID]*gridCellState, 256)
		}

		st = &gridCellState{tf: objc.Msg(cell, "textField"), align: alignUnknown, fill: fillUnknown}
		t.cells[cell] = st
	}

	tf := st.tf

	fs := t.fonts()

	font := fs.regular

	switch {
	case c.Italic:
		font = fs.italic
	case c.Mono:
		font = fs.mono
	}

	if font != st.font {
		objc.MsgIDs(tf, "setFont:", font)
		st.font = font
	}

	color := c.Color
	if color == objc.Nil {
		color = textColor(c.Secondary)
	}

	if color != st.color {
		objc.MsgIDs(tf, "setTextColor:", color)
		st.color = color
	}

	if len(c.Spans) > 0 {
		objc.MsgIDs(tf, "setAttributedStringValue:", attributed(c.Spans, font))
		// The attributed string may change the field's font, color and
		// alignment.
		st.font, st.color, st.align = objc.Nil, objc.Nil, alignUnknown
	} else {
		SetString(tf, c.Text)
	}

	align := TextAlignmentLeft
	if c.Right {
		align = TextAlignmentRight
	}

	align = c.Align.textAlignment(align)

	if align != st.align {
		objc.MsgInt(tf, "setAlignment:", align)
		st.align = align
	}

	if c.Fill != st.fill || c.Fill != objc.Nil {
		setCellFill(cell, c.Fill)
		st.fill = c.Fill
	}

	pad := max(c.TrailingPad, 0)
	if align != TextAlignmentRight {
		pad = 0
	}

	if h := textHeight(font); st.rowH != t.rowH || st.textH != h || st.trailingPad != pad {
		t.layOutGridCell(cell, tf, h, pad, col)
		st.rowH, st.textH, st.trailingPad = t.rowH, h, pad
	}
}

// layOutGridCell sizes cell to the row height and centers its text field
// vertically, inset on both sides (plus trailing pad for decimal alignment),
// aligned to the backing pixels. The text field's autoresizing mask keeps
// both margins when the table sets the cell's width. Frames instead of
// constraints keep the row layout of each prepared row from re-measuring
// every text field.
func (t *Table) layOutGridCell(cell, tf objc.ID, h, pad float64, col objc.ID) {
	w := objc.Send[Rect](cell, "frame").Size.Width
	if pad > 0 && col != objc.Nil {
		// Size cell to its column width first so NSViewWidthSizable records
		// the exact right margin (cellInset + pad) rather than clamping at a
		// smaller recycled or initial width. Only decimal-aligned cells pad,
		// so only they ask the column for its width.
		if colW := objc.Send[float64](col, "width"); colW > 0 {
			w = colW
		}
	}

	objc.Msg(cell, "setFrameSize:", Size{Width: w, Height: t.rowH})

	// h is an alignment-rect height (intrinsicContentSize), so place the
	// alignment rect and let the field add its insets. Like the constraint
	// engine, round the vertical origin half up to the backing pixel grid.
	scale := 1.0
	if win := objc.Msg(t.View, "window"); win != objc.Nil {
		scale = max(objc.Send[float64](win, "backingScaleFactor"), 1)
	}

	y := math.Floor((t.rowH-h)/2*scale+0.5) / scale
	pad = math.Floor(pad*scale+0.5) / scale
	r := objc.Send[Rect](tf, "frameForAlignmentRect:", MakeRect(cellInset, y, max(w-2*cellInset-pad, 0), h))
	objc.Msg(tf, "setFrame:", r)
}

// textHeight returns the height of a single-line grid label in font.
func textHeight(font objc.ID) float64 {
	if h, ok := textHeights[font]; ok {
		return h
	}

	if heightLabel == objc.Nil {
		heightLabel = objc.Retain(Label("X", 0))
	}

	objc.Msg(heightLabel, "setFont:", font)
	h := objc.Send[Size](heightLabel, "intrinsicContentSize").Height
	if len(textHeights) >= maxTextHeights {
		clear(textHeights)
	}

	textHeights[font] = h

	return h
}

// textColor returns the retained label or secondary label color.
func textColor(secondary bool) objc.ID {
	if labelColor == objc.Nil {
		labelColor = objc.Retain(SystemColor("labelColor"))
		secondaryColor = objc.Retain(SystemColor("secondaryLabelColor"))
	}

	if secondary {
		return secondaryColor
	}

	return labelColor
}

// symbolCell shows c.Symbol centered in a cell. Symbol cells are reused
// apart from text cells, so the text cells' fast path never sees them.
func symbolCell(tv objc.ID, c CellText) objc.ID {
	id := identifierString(&symbolCellNS, symbolCellID)

	cell := objc.MsgIDs(tv, "makeViewWithIdentifier:owner:", id, objc.Nil)
	if cell == objc.Nil {
		cell = objc.Msg(objc.New("NSTableCellView"), "autorelease")
		objc.Msg(cell, "setIdentifier:", id)

		img := objc.New("NSImageView")
		UseAutoLayout(img)
		objc.Msg(cell, "addSubview:", img)
		objc.Msg(cell, "setImageView:", img)
		objc.Release(img)
		Activate(
			Equal(Anchor(img, "centerXAnchor"), Anchor(cell, "centerXAnchor"), 0),
			Equal(Anchor(img, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0),
		)
	}

	label := c.ToolTip
	if label == "" {
		label = c.Text
	}

	img := objc.Msg(cell, "imageView")
	objc.Msg(img, "setImage:", SymbolImage(c.Symbol, label))

	tint := c.Color
	if tint == objc.Nil {
		tint = textColor(c.Secondary)
	}

	objc.Msg(img, "setContentTintColor:", tint)
	objc.Msg(cell, "setToolTip:", stringOrNil(c.ToolTip))

	return cell
}

// newGridCell makes a grid cell for rows of height rowH. Its text field uses
// frame layout (see layOutGridCell), never constraints.
// gridCellsMade counts grid cells made (tests).
var gridCellsMade int

func newGridCell(id objc.ID, rowH float64) objc.ID {
	gridCellsMade++

	cell := objc.Msg(objc.Msg(objc.Cls("NSTableCellView"), "alloc"), "initWithFrame:", MakeRect(0, 0, 100, rowH))
	objc.Msg(cell, "setIdentifier:", id)

	tf := Label("", 0)
	objc.Msg(tf, "setSelectable:", false)
	// One line by the line limit, not single-line mode: that mode lays out
	// with the system font's line height and clips other families (Menlo)
	// at large sizes. FormatCell already shows newlines as symbols.
	objc.Msg(tf, "setMaximumNumberOfLines:", int64(1))
	objc.Msg(tf, "setTranslatesAutoresizingMaskIntoConstraints:", true)
	objc.Msg(tf, "setAutoresizingMask:", autoresizeWidth|autoresizeMinY|autoresizeMaxY)
	objc.Msg(cell, "addSubview:", tf)
	objc.Msg(cell, "setTextField:", tf)

	return objc.Msg(cell, "autorelease")
}

// FontSize returns the table's cell font size.
func (t *Table) FontSize() float64 {
	if t.fontSize > 0 {
		return t.fontSize
	}

	return gridFontSize
}

// fonts returns the table's cell fonts.
func (t *Table) fonts() *fontSet { return fontsAt(t.family, t.FontSize()) }

// DecimalMetrics returns the advance of one digit and of the decimal
// separator sep in the table's regular cell font. When the font's digits
// do not share one width or sep is empty, ok is false. Main thread only.
func (t *Table) DecimalMetrics(sep string) (digitW, sepW float64, ok bool) {
	if sep == "" {
		return 0, 0, false
	}

	fs := t.fonts()
	if !fs.fixedDigits || fs.digitWidth <= 0 {
		return 0, 0, false
	}

	if w, hit := fs.sepWidths[sep]; hit {
		return fs.digitWidth, w, true
	}

	var w float64

	objc.WithPool(func() {
		pair := objc.Send[Size](objc.String("0"+sep+"0"), "sizeWithAttributes:", fs.measureRegular).Width
		two := objc.Send[Size](objc.String("00"), "sizeWithAttributes:", fs.measureRegular).Width
		w = pair - two
		if w <= 0 {
			w = objc.Send[Size](nsString(sep), "sizeWithAttributes:", fs.measureRegular).Width
		}
	})

	if w <= 0 {
		return 0, 0, false
	}

	if fs.sepWidths == nil || len(fs.sepWidths) >= maxSepWidths {
		fs.sepWidths = make(map[string]float64, 4)
	}

	fs.sepWidths[sep] = w

	return fs.digitWidth, w, true
}

// FontFamily returns the table's cell font family ("": the system's).
func (t *Table) FontFamily() string { return t.family }

// SetFontFamily draws the table's cells in an installed font family ("":
// the system's grid fonts; a family that is not installed draws in them
// too) and redraws it. Auto-fit refits the columns; the caller sets the
// row height (LineHeight).
func (t *Table) SetFontFamily(family string) {
	checkReentrancy("table font family")

	if family == t.family {
		return
	}

	t.family = family

	t.reloadView()
	t.queueFit()
}

// LineHeight returns the height of one line of the table's regular cell
// font, the least row height that shows it whole.
func (t *Table) LineHeight() float64 { return textHeight(t.fonts().regular) }

// SetFontSize gives the table its own cell font size (0: follow
// SetGridFontSize) and redraws it. The column titles scale with it
// (TitleFontSize) and the header row grows to fit them. Columns the user
// sized by hand scale with the font; auto-fit refits the others. The
// caller sets the row height.
func (t *Table) SetFontSize(size float64) {
	checkReentrancy("table font size")

	old := t.FontSize()
	t.fontSize = max(size, 0)

	now := t.FontSize()
	if now == old {
		// The grid size may have moved under an unchanged cell size.
		if t.TitleFontSize() != t.titleSize {
			rescaleHeader(t.View)
		}

		return
	}

	t.fit.applying = true

	t.batchColumnWidths(func() {
		for id := range t.fit.manual {
			if w := t.ColumnWidth(id); w > 0 {
				t.SetColumnWidth(id, w*now/old)
			}
		}
	})

	t.fit.applying = false

	rescaleHeader(t.View)
	t.reloadView()
	t.queueFit()
}

// commandScroll handles a scroll-wheel event's fields and reports whether
// the table consumed it (Command held and OnCommandScroll set). Momentum
// events are consumed without a call, so a swipe's inertia neither zooms
// nor scrolls.
func (t *Table) commandScroll(flags uint64, dy float64, precise bool, momentum uint64) bool {
	if t.opts.OnCommandScroll == nil || flags&ModCommand == 0 {
		return false
	}

	if momentum == 0 && dy != 0 {
		t.opts.OnCommandScroll(dy, precise)
	}

	return true
}

// MeasureTextWidth returns the single-line width of text in the table's
// regular or mono cell font.
func (t *Table) MeasureTextWidth(text string, mono bool) float64 {
	return measureAt(t.family, t.FontSize(), text, mono)
}

// MeasureTitleWidth returns the single-line width of text in the table's
// column-title font (TitleFontSize).
func (t *Table) MeasureTitleWidth(text string) float64 {
	return textWidthAt(t.family, t.FontSize(), text, FontHeader)
}

// SetRowHeight changes the row height (for a new grid font size).
func (t *Table) SetRowHeight(h float64) {
	checkReentrancy("table row height")

	t.rowH = h
	objc.Msg(t.View, "setRowHeight:", h)
	t.queueFit()
}

// ScrollToEnd scrolls the last row into view.
func (t *Table) ScrollToEnd() {
	if n := t.Rows(); n > 0 {
		objc.Msg(t.View, "scrollRowToVisible:", n-1)
	}
}

// VisibleHeaderRects returns flipped window content-view target rectangles for
// visible, non-hidden, sortable non-gutter column headers, bounded to limit.
func (t *Table) VisibleHeaderRects(window objc.ID, limit int) []TargetRect {
	if t == nil || t.View == objc.Nil || window == objc.Nil || limit <= 0 {
		return nil
	}

	header := objc.Msg(t.View, "headerView")
	if header == objc.Nil || !IsVisible(header) {
		return nil
	}

	vis := objc.Send[Rect](header, "visibleRect")
	if vis.Size.Width <= 0 || vis.Size.Height <= 0 {
		return nil
	}

	cols := objc.Msg(t.View, "tableColumns")
	nCols := int(objc.Send[uint64](cols, "count")) //nolint:gosec // bounded by column count
	if nCols == 0 {
		return nil
	}

	start, end := 0, nCols
	if tblVis := objc.Send[Rect](t.View, "visibleRect"); tblVis.Size.Width > 0 {
		rng := objc.Send[nsRange](t.View, "columnsInRect:", tblVis)
		if rng.Length > 0 {
			start = min(int(rng.Location), nCols)          //nolint:gosec // bounded by column count
			end = min(int(rng.Location+rng.Length), nCols) //nolint:gosec // bounded by column count
		}
	}

	out := make([]TargetRect, 0, min(end-start, limit))

	for i := start; i < end && len(out) < limit; i++ {
		if t.isRowHeader(i) {
			continue
		}

		col := objc.Msg(cols, "objectAtIndex:", uint64(i))
		if objc.Send[bool](col, "isHidden") {
			continue
		}

		id := t.columnID(col)
		if !t.columnSortable(id) {
			continue
		}

		hr := objc.Send[Rect](header, "headerRectOfColumn:", int64(i))
		cr, ok := ViewSubrectInContent(window, header, hr)
		if !ok {
			continue
		}

		out = append(out, TargetRect{
			Rect: cr,
			Row:  -1,
			Col:  id,
		})
	}

	return out
}

// VisibleRowRects returns flipped window content-view target rectangles for
// currently visible table rows, bounded to limit. It uses rowsInRect: so
// off-screen virtual rows are never touched.
func (t *Table) VisibleRowRects(window objc.ID, limit int) []TargetRect {
	if t == nil || t.View == objc.Nil || window == objc.Nil || limit <= 0 || !IsVisible(t.View) {
		return nil
	}

	vis := objc.Send[Rect](t.View, "visibleRect")
	if vis.Size.Width <= 0 || vis.Size.Height <= 0 {
		return nil
	}

	rows := objc.Send[nsRange](t.View, "rowsInRect:", vis)
	if rows.Length == 0 {
		return nil
	}

	total := t.Rows()
	start := min(int(rows.Location), total)           //nolint:gosec // bounded by row count
	end := min(int(rows.Location+rows.Length), total) //nolint:gosec // bounded by row count

	out := make([]TargetRect, 0, min(end-start, limit))

	for r := start; r < end && len(out) < limit; r++ {
		rr := objc.Send[Rect](t.View, "rectOfRow:", int64(r))
		cr, ok := ViewSubrectInContent(window, t.View, rr)
		if !ok {
			continue
		}

		out = append(out, TargetRect{
			Rect: cr,
			Row:  r,
		})
	}

	return out
}
