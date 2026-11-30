//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// Icon button geometry: the frame is larger than the glyph, so the hover
// highlight has a margin and the click target is not only the glyph.
const (
	iconButtonWidth  = 24.0
	iconButtonHeight = 22.0
	iconButtonRadius = 5.0
)

// NSTrackingArea options: entered/exited events while the app is active,
// for the view's visible rect (kept in sync by AppKit).
const (
	trackingMouseEnteredAndExited = 0x01
	trackingActiveInActiveApp     = 0x40
	trackingInVisibleRect         = 0x200
)

// iconButtonClass is an NSButton that highlights itself while the pointer
// is over it, the way toolbar buttons do, so a bare glyph reads as
// clickable (registered once; see objc.LazyClass).
var iconButtonClass = objc.LazyClass("BQUIIconButton", "NSButton", nil, func() []objc.Method {
	return []objc.Method{
		{Sel: "mouseEntered:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			if objc.Send[bool](self, "isEnabled") {
				SetIconHover(self, true)
			}
		}},
		{Sel: "mouseExited:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) { SetIconHover(self, false) }},
		// A button hidden under the pointer gets no exit event; without
		// this it would still glow when shown again.
		{Sel: "viewDidHide", Fn: func(self objc.ID, _ objc.SEL) { SetIconHover(self, false) }},
	}
})

// Icon names the SF Symbol an IconButton shows, optionally flipped left to
// right.
type Icon struct {
	Symbol   string
	Mirrored bool
}

type iconKey struct {
	icon Icon
	tip  string
}

// iconImages holds the image of each icon and tooltip, shared by the
// buttons of every window: a redrawn image's draw target lives as long as
// the app (see redrawnImage), so it is made once per icon, not once per
// button. The keys are the icons named in code, which bounds the map.
// Main thread only.
var iconImages = map[iconKey]objc.ID{}

// iconImage returns icon's button image, or nil when the symbol is unknown.
func iconImage(icon Icon, tip string) objc.ID {
	key := iconKey{icon, tip}
	if img, ok := iconImages[key]; ok {
		return img
	}

	src := SymbolImage(icon.Symbol, tip)
	if src == objc.Nil {
		return objc.Nil
	}

	// Auto Layout sizes a button's alignment rect, which AppKit derives
	// from a symbol's own alignment rect; the frame (and the hover fill)
	// would then outgrow the size set here, by a different amount for each
	// symbol. A redrawn image aligned on its whole canvas keeps frame ==
	// size (a symbol image ignores a custom alignment rect).
	size := objc.Send[Size](src, "size")
	img := objc.Retain(redrawnImage(src, tip, icon.Mirrored))
	objc.Msg(img, "setAlignmentRect:", MakeRect(0, 0, size.Width, size.Height))
	iconImages[key] = img

	return img
}

// IconButton creates a borderless image-only button that shows icon, runs
// fn, names itself in its tooltip and highlights on hover. Like a toolbar
// button its glyph stays neutral: secondary label color at rest, label
// color on hover, never the accent color (which reads as a selected or
// default button).
func IconButton(icon Icon, tip string, fn func()) objc.ID {
	img := iconImage(icon, tip)

	target := objc.NewTarget(func(objc.ID) { fn() })
	b := objc.Msg(iconButtonClass(), "buttonWithImage:target:action:",
		img, target, objc.Sel(objc.ActionSelector))
	objc.Own(b, target)
	objc.Msg(b, "setBordered:", false)
	objc.Msg(b, "setToolTip:", objc.String(tip))
	objc.Msg(b, "setContentTintColor:", SystemColor(iconRestTint))
	objc.Msg(b, "setWantsLayer:", true)
	objc.Msg(objc.Msg(b, "layer"), "setCornerRadius:", iconButtonRadius)
	UseAutoLayout(b)
	Activate(
		EqualConst(Anchor(b, "widthAnchor"), iconButtonWidth),
		EqualConst(Anchor(b, "heightAnchor"), iconButtonHeight),
	)

	area := objc.Msg(objc.Msg(objc.Cls("NSTrackingArea"), "alloc"), "initWithRect:options:owner:userInfo:",
		MakeRect(0, 0, 0, 0), uint64(trackingMouseEnteredAndExited|trackingActiveInActiveApp|trackingInVisibleRect), b, objc.Nil)
	objc.Msg(b, "addTrackingArea:", area)
	objc.Release(area)

	return b
}

// SetIconTip renames an IconButton showing icon: its tooltip and its
// image's accessibility description become tip.
func SetIconTip(b objc.ID, icon Icon, tip string) {
	if img := iconImage(icon, tip); img != objc.Nil {
		objc.Msg(b, "setImage:", img)
	}

	objc.Msg(b, "setToolTip:", objc.String(tip))
}

// Icon button glyph tints: dynamic system colors, so they follow the
// appearance.
const (
	iconRestTint     = "secondaryLabelColor"
	iconHoverTint    = "labelColor"
	iconDisabledTint = "tertiaryLabelColor"
)

// SetIconEnabled enables or disables an icon button. A disabled one shows
// a dimmer glyph and no hover highlight.
func SetIconEnabled(b objc.ID, on bool) {
	objc.Msg(b, "setEnabled:", on)

	if on {
		objc.Msg(b, "setContentTintColor:", SystemColor(iconRestTint))

		return
	}

	objc.Msg(objc.Msg(b, "layer"), "setBackgroundColor:", objc.Nil)
	objc.Msg(b, "setContentTintColor:", SystemColor(iconDisabledTint))
}

// SetIconHover shows or clears an icon button's hover highlight: a soft
// rounded fill behind the glyph, which brightens from the secondary to the
// primary label color. The fill is a translucent gray, so it reads in
// light and dark appearances alike (a layer color does not follow
// appearance changes).
func SetIconHover(b objc.ID, on bool) {
	layer := objc.Msg(b, "layer")
	if !objc.Send[bool](b, "isEnabled") {
		objc.Msg(layer, "setBackgroundColor:", objc.Nil)

		return
	}

	if !on {
		objc.Msg(layer, "setBackgroundColor:", objc.Nil)
		objc.Msg(b, "setContentTintColor:", SystemColor(iconRestTint))

		return
	}

	objc.Msg(layer, "setBackgroundColor:", objc.Msg(RGB(0.5, 0.5, 0.5, 0.22), "CGColor"))
	objc.Msg(b, "setContentTintColor:", SystemColor(iconHoverTint))
}

// IconTint names an icon button's glyph tint: "rest", "hover",
// "disabled", "accent", "none" or "other" (smoke checks).
func IconTint(b objc.ID) string {
	tint := objc.Msg(b, "contentTintColor")

	switch {
	case tint == objc.Nil:
		return "none"
	case objc.Send[bool](tint, "isEqual:", SystemColor(iconRestTint)):
		return "rest"
	case objc.Send[bool](tint, "isEqual:", SystemColor(iconHoverTint)):
		return "hover"
	case objc.Send[bool](tint, "isEqual:", SystemColor(iconDisabledTint)):
		return "disabled"
	case objc.Send[bool](tint, "isEqual:", SystemColor("controlAccentColor")):
		return "accent"
	}

	return "other"
}

// IconHovered reports whether an icon button shows its hover highlight
// (smoke checks).
func IconHovered(b objc.ID) bool {
	return objc.Msg(objc.Msg(b, "layer"), "backgroundColor") != objc.Nil
}
