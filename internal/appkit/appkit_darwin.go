//go:build darwin

// Package appkit holds hand-written AppKit bindings: only the classes,
// selectors and constants bqui uses. All functions must be called on the
// main thread.
//
// Ownership: a view constructor documented as autoreleased (NewView,
// NewCanvas, MagnifyingScroll and most controls) leaves the view to the
// view tree. Add it to a parent before the autorelease pool drains, and it
// lives as long as that parent; keep it past that only with objc.Retain
// and a matching objc.Release. A function documented as returning a
// retained object (+1), such as objc.New or NewWindow, leaves the release
// to the caller; any other returned object is borrowed.
package appkit

import (
	"runtime"
	"strings"

	"github.com/paulourio/bqui/internal/objc"
)

// Point mirrors CGPoint. objc defines it, Size and Rect next to the code
// that sends them.
type Point = objc.Point

// Size mirrors CGSize.
type Size = objc.Size

// Rect mirrors CGRect/NSRect.
type Rect = objc.Rect

// MakeRect builds a Rect.
func MakeRect(x, y, w, h float64) Rect {
	return Rect{Origin: Point{X: x, Y: y}, Size: Size{Width: w, Height: h}}
}

// TextAlignmentLeft is NSTextAlignmentLeft.
const TextAlignmentLeft int64 = 0

// NSTextAlignment Center and Right values swap between darwin/amd64
// (Right=1, Center=2) and darwin/arm64 (Center=1, Right=2) per Apple's
// <AppKit/NSText.h> TARGET_ABI_USES_IOS_VALUES.
var (
	// TextAlignmentCenter is NSTextAlignmentCenter for the target Darwin architecture.
	TextAlignmentCenter = textAlignmentForArch(2, 1)
	// TextAlignmentRight is NSTextAlignmentRight for the target Darwin architecture.
	TextAlignmentRight = textAlignmentForArch(1, 2)
)

func textAlignmentForArch(amd64Val, arm64Val int64) int64 {
	if runtime.GOARCH == "amd64" {
		return amd64Val
	}

	return arm64Val
}

// NSLayoutConstraintOrientation values.
const (
	OrientHorizontal int64 = 0
	OrientVertical   int64 = 1
)

// NSLayoutPriority values (32-bit float in AppKit).
const (
	PriorityDefaultLow  float32 = 250
	PriorityDefaultHigh float32 = 750
	PriorityRequired    float32 = 1000
)

const (
	lineBreakByWordWrapping   uint64 = 0
	lineBreakByCharWrapping   uint64 = 1
	lineBreakByTruncatingTail uint64 = 4
)

// nsString converts s to a non-nil autoreleased NSString, replacing invalid
// UTF-8 sequences with U+FFFD whenever objc.String returns nil. Use it for
// non-nullable AppKit selectors so malformed text never raises
// NSInvalidArgumentException while preserving objc.String's C-string semantics.
func nsString(s string) objc.ID {
	if id := objc.String(s); id != objc.Nil {
		return id
	}

	return objc.String(strings.ToValidUTF8(s, "\uFFFD"))
}

// Label creates a non-editable NSTextField label using the system font.
func Label(text string, pointSize float64) objc.ID {
	l := objc.Msg(objc.Cls("NSTextField"), "labelWithString:", nsString(text))
	if pointSize > 0 {
		objc.Msg(l, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", UISize(pointSize)))
	} else {
		FitUIFont(l)
	}

	objc.Msg(l, "setLineBreakMode:", lineBreakByTruncatingTail)

	return l
}

// SetToolTip sets a view's tooltip ("" removes it).
func SetToolTip(view objc.ID, tip string) { objc.Msg(view, "setToolTip:", stringOrNil(tip)) }

// SetSingleLine makes a label made by WrappingLabel keep to one line,
// cutting its end with "…", or wrap again.
func SetSingleLine(label objc.ID, single bool) {
	mode, lines := lineBreakByWordWrapping, int64(0)
	if single {
		mode, lines = lineBreakByTruncatingTail, 1
	}

	objc.Msg(label, "setLineBreakMode:", mode)
	objc.Msg(label, "setMaximumNumberOfLines:", lines)
	objc.Msg(label, "setUsesSingleLineMode:", single)
}

// WrappingLabel creates a non-editable, multi-line wrapping NSTextField label.
func WrappingLabel(text string, pointSize float64) objc.ID {
	l := objc.Msg(objc.Cls("NSTextField"), "wrappingLabelWithString:", nsString(text))
	if pointSize > 0 {
		objc.Msg(l, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", UISize(pointSize)))
	} else {
		FitUIFont(l)
	}

	objc.Msg(l, "setSelectable:", false)
	objc.Msg(l, "setLineBreakMode:", lineBreakByWordWrapping)
	objc.Msg(l, "setMaximumNumberOfLines:", int64(0))
	objc.Msg(l, "setUsesSingleLineMode:", false)
	SetCompressionResistance(l, OrientHorizontal, PriorityDefaultLow)
	SetCompressionResistance(l, OrientVertical, PriorityDefaultHigh)

	return l
}

// SetString sets the stringValue of a control.
func SetString(control objc.ID, s string) {
	objc.MsgIDs(control, "setStringValue:", nsString(s))
}

// maxCachedSymbols bounds cached SF Symbols images (bqui uses ~30 distinct
// symbols, so the cap prevents unbounded growth from dynamic callers).
const maxCachedSymbols = 256

var symbolImageCache = make(map[string]objc.ID)

// SymbolImage returns an SF Symbols image, or nil when the symbol is unknown.
// Images with an empty description (such as outline/table cell icons whose
// sibling text field already carries the title) are cached by symbol name.
func SymbolImage(name, description string) objc.ID {
	if description == "" {
		if img, ok := symbolImageCache[name]; ok {
			return img
		}

		img := objc.Msg(objc.Cls("NSImage"), "imageWithSystemSymbolName:accessibilityDescription:",
			nsString(name), objc.Nil)
		if img != objc.Nil && len(symbolImageCache) < maxCachedSymbols {
			symbolImageCache[name] = objc.Retain(img)
		}

		return img
	}

	return objc.Msg(objc.Cls("NSImage"), "imageWithSystemSymbolName:accessibilityDescription:",
		nsString(name), nsString(description))
}

// ColorSymbolImage returns an SF Symbols image drawn in color at pointSize,
// or nil when the symbol is unknown. It is not a template, so menus and
// buttons keep its color instead of tinting it like text.
func ColorSymbolImage(name, description string, color objc.ID, pointSize float64) objc.ID {
	img := SymbolImage(name, description)
	if img == objc.Nil {
		return objc.Nil
	}

	cfg := objc.Msg(objc.Cls("NSImageSymbolConfiguration"), "configurationWithPointSize:weight:", pointSize, 0.0) // NSFontWeightRegular
	cfg = objc.Msg(cfg, "configurationByApplyingConfiguration:",
		objc.Msg(objc.Cls("NSImageSymbolConfiguration"), "configurationWithPaletteColors:", objc.Array(color)))
	img = objc.Msg(img, "imageWithSymbolConfiguration:", cfg)
	objc.Msg(img, "setTemplate:", false)

	return img
}

// redrawnImage returns a template image that draws src on demand,
// optionally flipped left to right. It stays vector, so buttons tint it
// and it renders sharply at any backing scale. Unlike a symbol image it
// takes a custom alignment rect (AppKit ignores one set on a symbol).
func redrawnImage(src objc.ID, description string, mirror bool) objc.ID {
	objc.Retain(src) // drawn lazily, for as long as the image lives
	size := objc.Send[Size](src, "size")

	// The rep draws by sending its delegate the selector with itself as
	// the argument; rep owns draw and releases src when rep is deallocated.
	draw := objc.NewTarget(func(objc.ID) {
		if mirror {
			t := objc.Msg(objc.Cls("NSAffineTransform"), "transform")
			objc.Msg(t, "translateXBy:yBy:", size.Width, 0.0)
			objc.Msg(t, "scaleXBy:yBy:", -1.0, 1.0)
			objc.Msg(t, "concat")
		}

		objc.Msg(src, "drawInRect:", MakeRect(0, 0, size.Width, size.Height))
	})
	rep := objc.Msg(objc.Msg(objc.Cls("NSCustomImageRep"), "alloc"),
		"initWithDrawSelector:delegate:", objc.Sel(objc.ActionSelector), draw)
	objc.Own(rep, draw)
	objc.Tie(rep, func() { objc.Release(src) })
	objc.Msg(rep, "setSize:", size)

	img := objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSImage"), "alloc"), "initWithSize:", size), "autorelease")
	objc.Msg(img, "addRepresentation:", rep)
	objc.Release(rep)
	objc.Msg(img, "setTemplate:", true)
	objc.Msg(img, "setAccessibilityDescription:", stringOrNil(description))

	return img
}

var focusableViewClass = objc.LazyClass("BQUIFocusableView", "NSView", nil, func() []objc.Method {
	return []objc.Method{
		{Sel: "acceptsFirstResponder", Fn: func(objc.ID, objc.SEL) bool { return true }},
	}
})

// NewView returns an empty, autoreleased NSView that uses Auto Layout
// (see the package doc on ownership).
func NewView() objc.ID {
	v := objc.New("NSView")
	UseAutoLayout(v)

	return objc.Msg(v, "autorelease")
}

// NewFocusableView returns an empty, autoreleased NSView that uses Auto Layout
// and accepts first responder when its child table is hidden.
func NewFocusableView() objc.ID {
	v := objc.Msg(objc.Msg(focusableViewClass(), "alloc"), "init")
	UseAutoLayout(v)

	return objc.Msg(v, "autorelease")
}

// UseAutoLayout disables autoresizing-mask constraint translation.
func UseAutoLayout(v objc.ID) {
	objc.Msg(v, "setTranslatesAutoresizingMaskIntoConstraints:", false)
}

// Anchor returns a layout anchor of v, e.g. "leadingAnchor".
func Anchor(v objc.ID, name string) objc.ID {
	return objc.Msg(v, name)
}

// Equal returns an inactive constraint a == b + constant.
func Equal(a, b objc.ID, constant float64) objc.ID {
	return objc.Msg(a, "constraintEqualToAnchor:constant:", b, constant)
}

// EqualRatio returns an inactive constraint a == b * ratio for two widths
// or heights.
func EqualRatio(a, b objc.ID, ratio float64) objc.ID {
	return objc.Msg(a, "constraintEqualToAnchor:multiplier:", b, ratio)
}

// EqualConst returns an inactive constraint dimension == constant.
func EqualConst(dim objc.ID, constant float64) objc.ID {
	return objc.Msg(dim, "constraintEqualToConstant:", constant)
}

// GreaterOrEqual returns an inactive constraint a >= b + constant.
func GreaterOrEqual(a, b objc.ID, constant float64) objc.ID {
	return objc.Msg(a, "constraintGreaterThanOrEqualToAnchor:constant:", b, constant)
}

// LessOrEqual returns an inactive constraint a <= b + constant.
func LessOrEqual(a, b objc.ID, constant float64) objc.ID {
	return objc.Msg(a, "constraintLessThanOrEqualToAnchor:constant:", b, constant)
}

// GreaterOrEqualConst returns an inactive constraint dimension >= constant.
func GreaterOrEqualConst(dim objc.ID, constant float64) objc.ID {
	return objc.Msg(dim, "constraintGreaterThanOrEqualToConstant:", constant)
}

// LessOrEqualConst returns an inactive constraint dimension <= constant.
func LessOrEqualConst(dim objc.ID, constant float64) objc.ID {
	return objc.Msg(dim, "constraintLessThanOrEqualToConstant:", constant)
}

// SetCompressionResistance sets the content compression resistance priority
// (32-bit NSLayoutPriority) of v along orientation.
func SetCompressionResistance(v objc.ID, orientation int64, priority float32) {
	objc.Msg(v, "setContentCompressionResistancePriority:forOrientation:", priority, orientation)
}

// SetHuggingPriority sets the content hugging priority (32-bit
// NSLayoutPriority) of v along orientation.
func SetHuggingPriority(v objc.ID, orientation int64, priority float32) {
	objc.Msg(v, "setContentHuggingPriority:forOrientation:", priority, orientation)
}

// Activate activates constraints.
func Activate(constraints ...objc.ID) {
	objc.Msg(objc.Cls("NSLayoutConstraint"), "activateConstraints:", objc.Array(constraints...))
}

// AddFilling adds child to parent pinned to all edges with an inset.
func AddFilling(parent, child objc.ID, inset float64) {
	UseAutoLayout(child)
	objc.Msg(parent, "addSubview:", child)
	Activate(
		Equal(Anchor(child, "leadingAnchor"), Anchor(parent, "leadingAnchor"), inset),
		Equal(Anchor(child, "trailingAnchor"), Anchor(parent, "trailingAnchor"), -inset),
		Equal(Anchor(child, "topAnchor"), Anchor(parent, "topAnchor"), inset),
		Equal(Anchor(child, "bottomAnchor"), Anchor(parent, "bottomAnchor"), -inset),
	)
}

// AddCenteredWrapping adds child to parent centered in both axes, with
// wrapping configured and leading/trailing bounded by inset.
func AddCenteredWrapping(parent, child objc.ID, inset float64) {
	if parent == objc.Nil || child == objc.Nil {
		return
	}

	UseAutoLayout(child)
	objc.Msg(parent, "addSubview:", child)

	if objc.RespondsTo(child, "cell") {
		if cell := objc.Msg(child, "cell"); cell != objc.Nil && objc.RespondsTo(cell, "setWraps:") {
			objc.Msg(cell, "setWraps:", true)
		}
	}

	if objc.RespondsTo(child, "setPreferredMaxLayoutWidth:") {
		objc.Msg(child, "setPreferredMaxLayoutWidth:", float64(0))
	}

	if objc.RespondsTo(child, "setUsesSingleLineMode:") {
		objc.Msg(child, "setUsesSingleLineMode:", false)
	}

	if objc.RespondsTo(child, "setMaximumNumberOfLines:") {
		objc.Msg(child, "setMaximumNumberOfLines:", int64(0))
	}

	if objc.RespondsTo(child, "setLineBreakMode:") {
		objc.Msg(child, "setLineBreakMode:", lineBreakByWordWrapping)
	}

	if objc.RespondsTo(child, "setAlignment:") {
		objc.Msg(child, "setAlignment:", TextAlignmentCenter)
	}

	SetCompressionResistance(child, OrientHorizontal, PriorityDefaultLow)
	SetCompressionResistance(child, OrientVertical, PriorityDefaultHigh)

	// Auto Layout anchors constrain the alignment rectangle rather than the raw
	// frame, so add horizontal alignment-rect padding (e.g. 2pt per side on
	// borderless NSTextField) to keep child's frame inside [inset, width-inset].
	leftInset, rightInset := inset, inset

	if objc.RespondsTo(child, "alignmentRectForFrame:") {
		const probeSize = 100.0

		ar := objc.Send[Rect](child, "alignmentRectForFrame:", MakeRect(0, 0, probeSize, probeSize))
		if ar.Origin.X > 0 {
			leftInset += ar.Origin.X
		}

		if rightPad := probeSize - (ar.Origin.X + ar.Size.Width); rightPad > 0 {
			rightInset += rightPad
		}
	}

	Activate(
		Equal(Anchor(child, "centerXAnchor"), Anchor(parent, "centerXAnchor"), 0),
		Equal(Anchor(child, "centerYAnchor"), Anchor(parent, "centerYAnchor"), 0),
		GreaterOrEqual(Anchor(child, "leadingAnchor"), Anchor(parent, "leadingAnchor"), leftInset),
		LessOrEqual(Anchor(child, "trailingAnchor"), Anchor(parent, "trailingAnchor"), -rightInset),
	)
}

// SetContentMinSize sets window's minimum content size.
func SetContentMinSize(window objc.ID, w, h float64) {
	if window == objc.Nil {
		return
	}

	objc.Msg(window, "setContentMinSize:", Size{Width: w, Height: h})
}

// SetIdentifier sets the NSUserInterfaceItemIdentifier of a view or item.
func SetIdentifier(v objc.ID, id string) {
	objc.Msg(v, "setIdentifier:", nsString(id))
}

// OSVersion returns NSProcessInfo's human-readable OS version string.
func OSVersion() string {
	pi := objc.Msg(objc.Cls("NSProcessInfo"), "processInfo")

	return objc.GoString(objc.Msg(pi, "operatingSystemVersionString"))
}

// constant reads an exported AppKit NSString constant, falling back to its
// documented value when the symbol is missing (older OS versions).
func constant(name, fallback string) objc.ID {
	if id, err := objc.Const(objc.AppKit, name); err == nil && id != objc.Nil {
		return id
	}

	return objc.String(fallback)
}
