//go:build darwin

package appkit

import (
	"math"

	"github.com/paulourio/bqui/internal/objc"
)

// TabBar is a select-one segmented control: a rounded track split into
// equal segments, the selected one drawn as a raised pill. Inspector panes
// use it because, in the macOS 26 inspector, bezeled controls (segmented
// controls and push buttons alike) draw nothing for their unselected
// parts. The track and pill are drawn by the bar itself; each segment is a
// borderless button that fills its whole segment, so a click anywhere in
// it selects the tab, not only a click on its title.
type TabBar struct {
	View    objc.ID
	buttons []objc.ID
	labels  []string
	enabled []bool
	sel     int
	change  func(int)
	height  objc.ID // the bar's height constraint
}

const (
	tabBarHeight = 26.0
	tabInset     = 2.0 // between the track and the segments
	tabRadius    = 7.0
	tabFontSize  = 12.0
)

// NewTabBar creates a tab bar; onChange receives the clicked index.
func NewTabBar(labels []string, onChange func(index int)) *TabBar {
	t := &TabBar{change: onChange}

	for i, l := range labels {
		b := Button(l, func() { t.click(i) })
		objc.Msg(b, "setBordered:", false)
		t.buttons = append(t.buttons, b)
		t.labels = append(t.labels, l)
		t.enabled = append(t.enabled, true)
	}

	t.View = NewCanvas(t)
	UseAutoLayout(t.View)

	row := objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(t.buttons...))
	objc.Msg(row, "setSpacing:", 0.0)
	objc.Msg(row, "setDistribution:", int64(stackFillEqually))
	AddFilling(t.View, row, tabInset)
	t.height = EqualConst(Anchor(t.View, "heightAnchor"), math.Ceil(UISize(tabBarHeight)))
	Activate(t.height)

	for _, b := range t.buttons {
		Activate(Equal(Anchor(b, "heightAnchor"), Anchor(row, "heightAnchor"), 0))
	}

	t.Select(0)

	return t
}

// stackFillEqually is NSStackViewDistributionFillEqually.
const stackFillEqually = 1

func (t *TabBar) click(i int) {
	if i < 0 || i >= len(t.buttons) || !t.enabled[i] {
		return
	}

	t.Select(i)
	if t.change != nil {
		t.change(i)
	}
}

// segment returns tab i's rectangle in the bar's (flipped) coordinates.
func (t *TabBar) segment(bounds Rect, i int) Rect {
	if len(t.buttons) == 0 {
		return Rect{}
	}

	w := (bounds.Size.Width - 2*tabInset) / float64(len(t.buttons))

	return MakeRect(tabInset+float64(i)*w, tabInset, w, bounds.Size.Height-2*tabInset)
}

// Draw paints the track and the selected tab's pill. It runs inside
// drawRect:, so the dynamic system colors resolve for the bar's
// appearance and follow light and dark mode.
func (t *TabBar) Draw(bounds Rect) {
	FillRoundedRect(bounds, tabRadius, SystemColor("quaternaryLabelColor"))

	if t.sel < 0 || t.sel >= len(t.buttons) {
		return
	}

	pill := t.segment(bounds, t.sel)
	FillRoundedRect(pill, tabRadius-tabInset, SystemColor("controlColor"))
	StrokeRoundedRect(pill, tabRadius-tabInset, 0.5, SystemColor("separatorColor"))
}

// MouseDown selects the tab under a click on the track's margin, outside
// every button.
func (t *TabBar) MouseDown(p Point) {
	if len(t.buttons) == 0 {
		return
	}

	bounds := objc.Send[Rect](t.View, "bounds")
	if bounds.Size.Width <= 0 {
		return
	}

	w := (bounds.Size.Width - 2*tabInset) / float64(len(t.buttons))
	if w <= 0 {
		i := 0
		if p.X >= bounds.Size.Width/2 {
			i = len(t.buttons) - 1
		}
		t.click(i)

		return
	}

	i := int((p.X - tabInset) / w)
	t.click(min(max(i, 0), len(t.buttons)-1))
}

// restyle colors each title (the selected one semibold in the label
// color, others secondary, disabled ones tertiary) and redraws the pill.
func (t *TabBar) restyle() {
	fontKey, colorKey := attributeKeys()
	style := objc.New("NSMutableParagraphStyle")
	defer objc.Release(style)

	objc.Msg(style, "setAlignment:", TextAlignmentCenter)
	paraKey := constant("NSParagraphStyleAttributeName", "NSParagraphStyle")

	for i, b := range t.buttons {
		color, weight := SystemColor("secondaryLabelColor"), WeightRegular

		switch {
		case !t.enabled[i]:
			color = SystemColor("tertiaryLabelColor")
		case i == t.sel:
			color, weight = SystemColor("labelColor"), WeightSemibold
		}

		attrs := objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObjects:forKeys:",
			objc.Array(UIFont(tabFontSize, weight, false), color, style), objc.Array(fontKey, colorKey, paraKey))
		title := objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSAttributedString"), "alloc"), "initWithString:attributes:", nsString(t.labels[i]), attrs), "autorelease")
		objc.Msg(b, "setAttributedTitle:", title)
	}

	SetNeedsDisplay(t.View)
}

// RescaleUI follows a new interface font size: the titles and the bar's
// height (RescaleView).
func (t *TabBar) RescaleUI(float64) {
	objc.Msg(t.height, "setConstant:", math.Ceil(UISize(tabBarHeight)))
	t.restyle()
}

// Selected returns the selected tab.
func (t *TabBar) Selected() int { return t.sel }

// Select selects a tab without firing the callback.
func (t *TabBar) Select(i int) {
	t.sel = i
	t.restyle()
}

// SetEnabled enables or disables one tab.
func (t *TabBar) SetEnabled(i int, enabled bool) {
	t.enabled[i] = enabled
	t.restyle()
}

// Enabled reports whether a tab is enabled.
func (t *TabBar) Enabled(i int) bool { return t.enabled[i] }

// Button returns one tab's button (diagnostics).
func (t *TabBar) Button(i int) objc.ID { return t.buttons[i] }

// Len is the number of tabs.
func (t *TabBar) Len() int { return len(t.buttons) }
