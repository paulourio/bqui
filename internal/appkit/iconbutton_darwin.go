//go:build darwin

package appkit

import (
	"math"

	"github.com/paulourio/bqui/internal/objc"
)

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

// maxIconImages bounds iconImages so dynamic tooltips cannot grow the cache
// without limit.
const maxIconImages = 256

// iconImages holds the image of each icon and tooltip, shared by buttons.
// When full, cached entries are released (existing buttons retain their own
// NSImage) and rebuilt on demand. Main thread only.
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

	if len(iconImages) >= maxIconImages {
		for _, cached := range iconImages {
			objc.Release(cached)
		}

		clear(iconImages)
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
	b := newIconButton(iconImage(icon, tip), tip, fn)
	Activate(
		EqualConst(Anchor(b, "widthAnchor"), iconButtonWidth),
		EqualConst(Anchor(b, "heightAnchor"), iconButtonHeight),
	)

	return b
}

// newIconButton is an IconButton without its size constraints.
func newIconButton(img objc.ID, tip string, fn func()) objc.ID {
	target := objc.NewTarget(func(objc.ID) { fn() })
	b := objc.Msg(iconButtonClass(), "buttonWithImage:target:action:",
		img, target, objc.Sel(objc.ActionSelector))
	objc.Own(b, target)
	objc.Msg(b, "setBordered:", false)
	SetToolTip(b, tip)
	objc.Msg(b, "setContentTintColor:", SystemColor(iconRestTint))
	objc.Msg(b, "setWantsLayer:", true)
	objc.Msg(objc.Msg(b, "layer"), "setCornerRadius:", iconButtonRadius)
	UseAutoLayout(b)

	area := objc.Msg(objc.Msg(objc.Cls("NSTrackingArea"), "alloc"), "initWithRect:options:owner:userInfo:",
		MakeRect(0, 0, 0, 0), uint64(trackingMouseEnteredAndExited|trackingActiveInActiveApp|trackingInVisibleRect), b, objc.Nil)
	objc.Msg(b, "addTrackingArea:", area)
	objc.Release(area)

	return b
}

// Titled icon button geometry: the glyph and title sit between equal
// side paddings. With imageHugsTitle the cell puts the title its own
// 2 pt after the glyph and centres the pair, so each side gets one pad.
const (
	titledIconPad      = 6.0
	titledIconGap      = 2.0  // AppKit's image-title spacing
	titledIconFontSize = 11.0 // scaled by UISize
	nsImageOnly        = int64(1)
	nsImageLeading     = int64(7)
	// titledIconWidthID and titledIconHeightID name the size constraints
	// TitledIconButton owns.
	titledIconWidthID  = "bqui.titledIconWidth"
	titledIconHeightID = "bqui.titledIconHeight"
)

// TitledIconButton creates an IconButton that also shows title after its
// glyph, the way a toolbar item with a label does: neutral tint, hover
// fill, no underline or accent colour. SetTitledIconCompact switches it
// to the glyph alone.
func TitledIconButton(icon Icon, title string, fn func()) objc.ID {
	b := newIconButton(iconImage(icon, title), "", fn)
	objc.Msg(b, "setImageHugsTitle:", true)

	width := EqualConst(Anchor(b, "widthAnchor"), TitledIconWidth(icon, title))
	objc.Msg(width, "setIdentifier:", objc.String(titledIconWidthID))
	height := EqualConst(Anchor(b, "heightAnchor"), titledIconHeight())
	objc.Msg(height, "setIdentifier:", objc.String(titledIconHeightID))
	Activate(width, height)
	SetTitledIconCompact(b, icon, title, false)

	return b
}

// SetTitledIconCompact shows a TitledIconButton as glyph and title, or,
// when compact (a narrow line), as the glyph alone with title as its
// tooltip. It also sets the title font and the button's size for the
// current interface size (UISize), so calling it again after a live
// font_size change re-measures the button.
func SetTitledIconCompact(b objc.ID, icon Icon, title string, compact bool) {
	if img := iconImage(icon, title); img != objc.Nil {
		objc.Msg(b, "setImage:", img)
	}

	shown, tip, pos := title, "", nsImageLeading
	if compact {
		shown, tip, pos = "", title, nsImageOnly
	}

	objc.Msg(b, "setFont:", titledIconFont())
	objc.Msg(b, "setTitle:", nsString(shown))
	objc.Msg(b, "setImagePosition:", pos)
	SetToolTip(b, tip)

	for _, c := range objc.ArrayItems(objc.Msg(b, "constraints")) {
		switch objc.GoString(objc.Msg(c, "identifier")) {
		case titledIconWidthID:
			objc.Msg(c, "setConstant:", TitledIconWidth(icon, shown))
		case titledIconHeightID:
			objc.Msg(c, "setConstant:", titledIconHeight())
		}
	}
}

// titledIconHeight is an icon button's height, grown with the interface
// size so a large title keeps a margin inside the hover fill.
func titledIconHeight() float64 {
	return max(iconButtonHeight, math.Ceil(UISize(iconButtonHeight)))
}

// TitledIconWidth is the width of a TitledIconButton showing icon and
// title; with an empty title, that of the glyph alone (an IconButton's).
func TitledIconWidth(icon Icon, title string) float64 {
	if title == "" {
		return iconButtonWidth
	}

	glyph := 0.0
	if img := iconImage(icon, title); img != objc.Nil {
		glyph = objc.Send[Size](img, "size").Width + titledIconGap
	}

	text := measureStringWithFont(title, titledIconFont()).Width

	return math.Ceil(text + glyph + 2*titledIconPad)
}

func titledIconFont() objc.ID {
	return objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", UISize(titledIconFontSize))
}

// TitledIconLayout is where a TitledIconButton's cell draws its glyph and
// title inside the button: the space before the glyph (Lead), between
// glyph and title text (Gap), and after the text (Trail); Fits is false
// when the button is smaller than the cell's content, so the title is cut.
type TitledIconLayout struct {
	Lead, Gap, Trail float64
	Fits             bool
}

// MeasureTitledIcon reads a TitledIconButton's layout from its cell's
// image and title rects in its bounds (its fitting size outside a
// window; tests and smoke checks).
func MeasureTitledIcon(b objc.ID) TitledIconLayout {
	bounds := ViewBounds(b)
	if objc.Msg(b, "window") == objc.Nil { // not laid out: the size its constraints give
		fit := objc.Send[Size](b, "fittingSize")
		bounds = MakeRect(0, 0, fit.Width, fit.Height)
	}

	cell := objc.Msg(b, "cell")
	img := objc.Send[Rect](cell, "imageRectForBounds:", bounds)
	title := objc.Send[Rect](cell, "titleRectForBounds:", bounds)
	need := objc.Send[Size](cell, "cellSize")
	text := measureStringWithFont(objc.GoString(objc.Msg(b, "title")), objc.Msg(b, "font")).Width

	const slack = 0.5

	// A borderless button centres its title in the title rect.
	start := title.Origin.X + max(0, (title.Size.Width-text)/2)

	return TitledIconLayout{
		Lead:  img.Origin.X,
		Gap:   start - (img.Origin.X + img.Size.Width),
		Trail: bounds.Size.Width - (start + text),
		Fits: bounds.Size.Width+slack >= need.Width && bounds.Size.Height+slack >= need.Height &&
			title.Size.Width+slack >= text,
	}
}

// TitleUnderlined reports whether a button's title starts underlined, as
// a LinkButton's does (smoke checks).
func TitleUnderlined(b objc.ID) bool {
	attr := objc.Msg(b, "attributedTitle")
	if attr == objc.Nil || objc.Send[uint64](attr, "length") == 0 {
		return false
	}

	underline := constant("NSUnderlineStyleAttributeName", "NSUnderline")
	v := objc.Msg(attr, "attribute:atIndex:effectiveRange:", underline, uint64(0), objc.Nil)

	return v != objc.Nil && objc.Send[int64](v, "integerValue") != 0
}

// IsIconButton reports whether b was made by IconButton or
// TitledIconButton (smoke checks).
func IsIconButton(b objc.ID) bool {
	return b != objc.Nil && objc.Send[bool](b, "isKindOfClass:", iconButtonClass())
}

// SetIconTip renames an IconButton showing icon: its tooltip and its
// image's accessibility description become tip.
func SetIconTip(b objc.ID, icon Icon, tip string) {
	if img := iconImage(icon, tip); img != objc.Nil {
		objc.Msg(b, "setImage:", img)
	}

	SetToolTip(b, tip)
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
