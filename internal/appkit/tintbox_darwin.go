//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// TintBox is a rounded box drawn in a system color: a 1 pt border, or
// none, and a fill of the color at some alpha. An NSBox keeps a color as
// it was when set, so a fill derived from a dynamic color (labelColor at
// 5%) stayed dark mode's white after a switch to light mode, where it
// vanished; a TintBox resolves its colors again whenever its appearance
// changes.
type TintBox struct {
	View objc.ID

	tint   objc.ID
	border bool
	fill   float64
}

var (
	tintBoxes    objc.Registry[*TintBox]
	tintBoxClass = objc.LazyClass("BQUITintBox", "NSBox", nil, func() []objc.Method {
		return []objc.Method{{Sel: "viewDidChangeEffectiveAppearance", Fn: func(self objc.ID, cmd objc.SEL) {
			objc.SendSuperOf[objc.ID](self, objc.Cls("NSBox"), cmd)

			if t, ok := tintBoxes.Get(self); ok {
				t.apply()
			}
		}}}
	})
)

// NewTintBox makes an empty box with corners of radius, for Auto Layout;
// its content view holds what it shows. The caller owns View (+1).
func NewTintBox(radius float64) *TintBox {
	t := &TintBox{}
	t.View = objc.Msg(objc.Msg(tintBoxClass(), "alloc"), "init")
	tintBoxes.Bind(t.View, t)

	objc.Msg(t.View, "setBoxType:", boxTypeCustom)
	objc.Msg(t.View, "setTitlePosition:", bannerNoTitle)
	objc.Msg(t.View, "setBorderWidth:", 0.0)
	objc.Msg(t.View, "setCornerRadius:", radius)
	objc.Msg(t.View, "setContentViewMargins:", Size{Width: 0, Height: 0})
	objc.Msg(t.View, "setFillColor:", SystemColor("clearColor"))
	UseAutoLayout(t.View)

	return t
}

// SetColors draws the box in the system color tint: its border when border
// is set, and a fill of tint at alpha fill (0: none).
func (t *TintBox) SetColors(tint objc.ID, border bool, fill float64) {
	t.tint, t.border, t.fill = tint, border, fill
	t.apply()
}

// apply gives the box its colors resolved for its own appearance.
func (t *TintBox) apply() {
	if t.tint == objc.Nil {
		return
	}

	var color objc.ID

	DrawAs(t.View, func() {
		color = objc.Msg(t.tint, "colorUsingColorSpace:", objc.Msg(objc.Cls("NSColorSpace"), "sRGBColorSpace"))
	})

	if color == objc.Nil {
		color = t.tint
	}

	width := 0.0
	if t.border {
		width = 1.0
	}

	objc.Msg(t.View, "setBorderColor:", color)
	objc.Msg(t.View, "setBorderWidth:", width)
	objc.Msg(t.View, "setFillColor:", objc.Msg(color, "colorWithAlphaComponent:", t.fill))
}
