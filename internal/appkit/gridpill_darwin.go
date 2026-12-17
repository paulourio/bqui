//go:build darwin

package appkit

import (
	"math"

	"github.com/paulourio/bqui/internal/objc"
)

// Pill table cells: a rounded tinted badge around a single line of medium-weight
// text (CellText.Pill). Pill cells are reused apart from grid cells, so the
// results grid's fast path never sees them. On an emphasized selected row
// (NSBackgroundStyleEmphasized), AppKit sends setBackgroundStyle: and the pill
// switches to translucent white with white text so it stays legible over the
// accent selection highlight; on an unemphasized selection (such as when focus
// stays in a search field) the tinted pill remains visible.

const (
	pillCellID                = "BQUIPillCell"
	badgeTextCellID           = "BQUIBadgeTextCell"
	pillCornerRadius          = 4.0
	pillPadX                  = 6.0
	pillPadY                  = 1.5
	badgeTextGap              = 6.0
	pillMinFontSize           = 9.0
	pillEmphasizedAlpha       = 0.22
	backgroundStyleEmphasized = int64(1)
)

type pillState struct {
	box, tf     objc.ID
	textTF      objc.ID // trailing text field for badge+text cells (Nil for pill-only cells)
	fill, color objc.ID // retained colors for the unemphasized state
}

var (
	pillCellNS         objc.ID
	badgeTextCellNS    objc.ID
	pillEmphasizedFill objc.ID
	pillEmphasizedText objc.ID
	pillCells          objc.Registry[*pillState] // BQUIPillCellView / BQUIBadgeTextCellView → its pill state

	pillCellClass = objc.LazyClass("BQUIPillCellView", "NSTableCellView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "setBackgroundStyle:", Fn: func(self objc.ID, cmd objc.SEL, style int64) {
				objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableCellView"), cmd, style)
				if p, ok := pillCells.Get(self); ok {
					applyPillStyle(p, style == backgroundStyleEmphasized)
				}
			}},
		}
	})

	badgeTextCellClass = objc.LazyClass("BQUIBadgeTextCellView", "NSTableCellView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "setBackgroundStyle:", Fn: func(self objc.ID, cmd objc.SEL, style int64) {
				objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableCellView"), cmd, style)
				if p, ok := pillCells.Get(self); ok {
					applyPillStyle(p, style == backgroundStyleEmphasized)
				}
			}},
		}
	})
)

// pillLabelPad is the label's own text inset on each side, which AppKit adds
// to the text's width.
const pillLabelPad = 2.0

// PillColumnWidth is the narrowest column width that shows every label in
// a pill cell (CellText.Pill) at the table's font size, and the title.
func (t *Table) PillColumnWidth(title string, labels []string) float64 {
	font := t.pillFont()
	w := TextWidth(title, FontHeader) + 2*cellInset

	for _, l := range labels {
		w = max(w, FontTextWidth(l, font)+2*(pillLabelPad+pillPadX+cellInset))
	}

	return math.Ceil(w)
}

func (t *Table) pillFont() objc.ID {
	return SystemFont(max(t.FontSize()-1, pillMinFontSize), WeightMedium, false)
}

func badgeBoxWidth(label string, font objc.ID) float64 {
	return math.Ceil(FontTextWidth(label, font) + 2*(pillLabelPad+pillPadX))
}

func (t *Table) pillCell(tv objc.ID, c CellText) objc.ID {
	id := identifierString(&pillCellNS, pillCellID)

	cell := objc.MsgIDs(tv, "makeViewWithIdentifier:owner:", id, objc.Nil)
	var p *pillState
	if cell == objc.Nil {
		cell = objc.Msg(objc.Msg(objc.Msg(pillCellClass(), "alloc"), "init"), "autorelease")
		objc.Msg(cell, "setIdentifier:", id)

		box := objc.New("NSBox")
		objc.Msg(box, "setBoxType:", boxCustom)
		objc.Msg(box, "setTitlePosition:", noTitle)
		objc.Msg(box, "setBorderWidth:", 0.0)
		objc.Msg(box, "setCornerRadius:", pillCornerRadius)
		objc.Msg(box, "setContentViewMargins:", Size{Width: 0, Height: 0})
		UseAutoLayout(box)

		tf := Label("", 0)
		objc.Msg(tf, "setSelectable:", false)
		objc.Msg(tf, "setMaximumNumberOfLines:", int64(1))
		SetHuggingPriority(tf, OrientHorizontal, PriorityDefaultHigh)
		SetCompressionResistance(tf, OrientHorizontal, PriorityDefaultLow)
		UseAutoLayout(tf)

		content := objc.Msg(box, "contentView")
		objc.Msg(content, "addSubview:", tf)
		Activate(
			Equal(Anchor(tf, "leadingAnchor"), Anchor(content, "leadingAnchor"), pillPadX),
			Equal(Anchor(tf, "trailingAnchor"), Anchor(content, "trailingAnchor"), -pillPadX),
			Equal(Anchor(tf, "topAnchor"), Anchor(content, "topAnchor"), pillPadY),
			Equal(Anchor(tf, "bottomAnchor"), Anchor(content, "bottomAnchor"), -pillPadY),
		)

		objc.Msg(cell, "addSubview:", box)
		objc.Msg(cell, "setTextField:", tf)
		objc.Release(box)
		Activate(
			Equal(Anchor(box, "leadingAnchor"), Anchor(cell, "leadingAnchor"), cellInset),
			Equal(Anchor(box, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0),
			LessOrEqual(Anchor(box, "trailingAnchor"), Anchor(cell, "trailingAnchor"), -cellInset),
		)

		p = &pillState{box: box, tf: tf}
		pillCells.Bind(cell, p)
		objc.Tie(cell, func() { releasePillColors(p) })
	} else {
		p, _ = pillCells.Get(cell)
	}

	if p != nil {
		objc.Msg(p.tf, "setFont:", SystemFont(max(t.FontSize()-1, pillMinFontSize), WeightMedium, false))
		SetString(p.tf, c.Text)

		color := c.Color
		if color == objc.Nil {
			color = textColor(c.Secondary)
		}

		setPillColors(p, c.Pill, color)
		applyPillStyle(p, objc.Send[int64](cell, "backgroundStyle") == backgroundStyleEmphasized)
	}

	objc.Msg(cell, "setToolTip:", stringOrNil(c.ToolTip))

	return cell
}

func setPillColors(p *pillState, fill, color objc.ID) {
	if fill != p.fill {
		if fill != objc.Nil {
			objc.Retain(fill)
		}
		if p.fill != objc.Nil {
			objc.Release(p.fill)
		}
		p.fill = fill
	}

	if color != p.color {
		if color != objc.Nil {
			objc.Retain(color)
		}
		if p.color != objc.Nil {
			objc.Release(p.color)
		}
		p.color = color
	}
}

func releasePillColors(p *pillState) {
	if p.fill != objc.Nil {
		objc.Release(p.fill)
		p.fill = objc.Nil
	}
	if p.color != objc.Nil {
		objc.Release(p.color)
		p.color = objc.Nil
	}
}

func applyPillStyle(p *pillState, emphasized bool) {
	if emphasized {
		if pillEmphasizedFill == objc.Nil {
			pillEmphasizedFill = objc.Retain(RGB(1, 1, 1, pillEmphasizedAlpha))
			pillEmphasizedText = objc.Retain(SystemColor("alternateSelectedControlTextColor"))
		}
		objc.Msg(p.box, "setFillColor:", pillEmphasizedFill)
		objc.Msg(p.tf, "setTextColor:", pillEmphasizedText)
		return
	}

	if p.fill != objc.Nil {
		objc.Msg(p.box, "setFillColor:", p.fill)
	}
	if p.color != objc.Nil {
		objc.Msg(p.tf, "setTextColor:", p.color)
	}
}

// CellPill reports whether the cell at (row, column) is a pill badge, and its
// current fill and text colours (tests and smoke checks).
func (t *Table) CellPill(row int, column string) (shown bool, fill, text objc.ID) {
	i := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(column))
	if i < 0 {
		return false, objc.Nil, objc.Nil
	}

	cell := objc.Msg(t.View, "viewAtColumn:row:makeIfNecessary:", i, int64(row), false)

	p, ok := pillCells.Get(cell)
	if !ok {
		return false, objc.Nil, objc.Nil
	}

	return true, objc.Msg(p.box, "fillColor"), objc.Msg(p.tf, "textColor")
}

// badgeTextCell renders a leading tinted pill badge (c.Badge) followed by
// trailing single-line text (c.Text), reused apart from grid cells so the
// results grid's fast path never sees it.
func (t *Table) badgeTextCell(tv objc.ID, c CellText) objc.ID {
	id := identifierString(&badgeTextCellNS, badgeTextCellID)

	cell := objc.MsgIDs(tv, "makeViewWithIdentifier:owner:", id, objc.Nil)
	var p *pillState
	if cell == objc.Nil {
		cell = objc.Msg(objc.Msg(objc.Msg(badgeTextCellClass(), "alloc"), "init"), "autorelease")
		objc.Msg(cell, "setIdentifier:", id)

		box := objc.New("NSBox")
		objc.Msg(box, "setBoxType:", boxCustom)
		objc.Msg(box, "setTitlePosition:", noTitle)
		objc.Msg(box, "setBorderWidth:", 0.0)
		objc.Msg(box, "setCornerRadius:", pillCornerRadius)
		objc.Msg(box, "setContentViewMargins:", Size{Width: 0, Height: 0})
		UseAutoLayout(box)

		pillTF := Label("", 0)
		objc.Msg(pillTF, "setSelectable:", false)
		objc.Msg(pillTF, "setMaximumNumberOfLines:", int64(1))
		SetHuggingPriority(pillTF, OrientHorizontal, PriorityRequired)
		SetCompressionResistance(pillTF, OrientHorizontal, PriorityRequired)
		UseAutoLayout(pillTF)

		content := objc.Msg(box, "contentView")
		objc.Msg(content, "addSubview:", pillTF)
		Activate(
			Equal(Anchor(pillTF, "leadingAnchor"), Anchor(content, "leadingAnchor"), pillPadX),
			Equal(Anchor(pillTF, "trailingAnchor"), Anchor(content, "trailingAnchor"), -pillPadX),
			Equal(Anchor(pillTF, "topAnchor"), Anchor(content, "topAnchor"), pillPadY),
			Equal(Anchor(pillTF, "bottomAnchor"), Anchor(content, "bottomAnchor"), -pillPadY),
		)

		textTF := Label("", 0)
		objc.Msg(textTF, "setSelectable:", false)
		objc.Msg(textTF, "setMaximumNumberOfLines:", int64(1))
		objc.Msg(textTF, "setLineBreakMode:", lineBreakByTruncatingTail)
		SetHuggingPriority(textTF, OrientHorizontal, PriorityDefaultLow)
		SetCompressionResistance(textTF, OrientHorizontal, PriorityDefaultLow)
		UseAutoLayout(textTF)

		objc.Msg(cell, "addSubview:", box)
		objc.Msg(cell, "addSubview:", textTF)
		// textTF is the cell's textField so AppKit adjusts its text color on
		// emphasized selection while setBackgroundStyle: updates the pill.
		objc.Msg(cell, "setTextField:", textTF)
		objc.Release(box)
		Activate(
			Equal(Anchor(box, "leadingAnchor"), Anchor(cell, "leadingAnchor"), cellInset),
			Equal(Anchor(box, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0),
			Equal(Anchor(textTF, "leadingAnchor"), Anchor(box, "trailingAnchor"), badgeTextGap),
			Equal(Anchor(textTF, "trailingAnchor"), Anchor(cell, "trailingAnchor"), -cellInset),
			Equal(Anchor(textTF, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0),
		)

		p = &pillState{box: box, tf: pillTF, textTF: textTF}
		pillCells.Bind(cell, p)
		objc.Tie(cell, func() { releasePillColors(p) })
	} else {
		p, _ = pillCells.Get(cell)
	}

	if p != nil {
		objc.Msg(p.tf, "setFont:", t.pillFont())
		SetString(p.tf, c.Badge)

		pillColor := c.BadgeColor
		if pillColor == objc.Nil {
			pillColor = textColor(true)
		}

		setPillColors(p, c.BadgeFill, pillColor)

		font := t.fonts().regular
		if c.Mono {
			font = t.fonts().mono
		}

		objc.Msg(p.textTF, "setFont:", font)

		txtColor := c.Color
		if txtColor == objc.Nil {
			txtColor = textColor(c.Secondary)
		}

		objc.Msg(p.textTF, "setTextColor:", txtColor)
		SetString(p.textTF, c.Text)

		applyPillStyle(p, objc.Send[int64](cell, "backgroundStyle") == backgroundStyleEmphasized)
	}

	objc.Msg(cell, "setToolTip:", stringOrNil(c.ToolTip))

	return cell
}

// CellBadge reports whether the cell at (row, column) is a badge+text cell,
// along with its badge label and trailing text (tests and smoke checks).
func (t *Table) CellBadge(row int, column string) (shown bool, badge, text string) {
	i := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(column))
	if i < 0 {
		return false, "", ""
	}

	cell := objc.Msg(t.View, "viewAtColumn:row:makeIfNecessary:", i, int64(row), false)

	p, ok := pillCells.Get(cell)
	if !ok || p.textTF == objc.Nil {
		return false, "", ""
	}

	return true, StringValue(p.tf), StringValue(p.textTF)
}
