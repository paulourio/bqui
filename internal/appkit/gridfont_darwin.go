//go:build darwin

package appkit

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// Grid font families. A table draws its cells in the system's grid fonts
// (family "") or in an installed family the user named. Numbers line up in
// a column only when every digit has one width: the system grid font has
// such digits, and another family is asked for its fixed-width digits (the
// OpenType tnum feature) and then measured, since not every font has them.

const (
	// fontWeightRegular is NSFontManager's regular weight (0–15 scale).
	fontWeightRegular = 5
	// kNumberSpacingType and kMonospacedNumbersSelector (CoreText's
	// SFNTLayoutTypes.h): the feature that asks for fixed-width digits.
	numberSpacingType         = 6
	monospacedNumbersSelector = 0
	// digitWidthTolerance is how far apart, in points, two digit advances
	// may be and still count as one width.
	digitWidthTolerance = 1e-3
	// maxFontFamilies bounds the families FontFamilies lists; a Mac with
	// more installed lists the first ones in the system's order.
	maxFontFamilies = 2048
	// familyProbeSize is the size FontFamilies measures each family at.
	familyProbeSize = 12.0
)

// fontKey names a fontSet: a family ("" for the system's) at a size.
type fontKey struct {
	family string
	size   float64
}

// newGridFonts returns the autoreleased regular, italic and mono cell fonts
// of family at size (mono is one point smaller). Without the family ("" or
// not installed) they are the system's grid fonts, and installed reports
// whether the family was found. A family's italic is its own italic face,
// else its regular; its mono font is itself when it is monospaced, else the
// system's monospaced font.
func newGridFonts(family string, size float64) (regular, italic, mono objc.ID, installed bool) {
	fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")

	if family != "" {
		if r := familyFont(fm, family, 0, size); r != objc.Nil {
			regular = withFixedDigits(r)
			italic = regular

			if it := familyFont(fm, family, italicFontMask, size); it != objc.Nil &&
				objc.Send[uint64](fm, "traitsOfFont:", it)&italicFontMask != 0 {
				italic = withFixedDigits(it)
			}

			mono = objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", size-1, 0.0)
			if objc.Send[bool](r, "isFixedPitch") {
				if m := familyFont(fm, family, 0, size-1); m != objc.Nil {
					mono = withFixedDigits(m)
				}
			}

			return regular, italic, mono, true
		}
	}

	regular = objc.Msg(objc.Cls("NSFont"), "monospacedDigitSystemFontOfSize:weight:", size, 0.0)
	italic = objc.Msg(fm, "convertFont:toHaveTrait:", regular, italicFontMask)
	mono = objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", size-1, 0.0)

	return regular, italic, mono, family == ""
}

// familyFont returns family's regular-weight font with traits at size
// (autoreleased; nil when the family is not installed).
func familyFont(fm objc.ID, family string, traits uint64, size float64) objc.ID {
	return objc.Msg(fm, "fontWithFamily:traits:weight:size:", objc.String(family), traits, int64(fontWeightRegular), size)
}

var featureKeys struct{ settings, typ, selector objc.ID }

// withFixedDigits returns font asking for its fixed-width digits, or font
// itself when the descriptor cannot be built. A font without the feature
// ignores it: measure the digits to know (hasFixedDigits).
func withFixedDigits(font objc.ID) objc.ID {
	if featureKeys.settings == objc.Nil {
		featureKeys.settings = objc.Retain(constant("NSFontFeatureSettingsAttribute", "NSCTFontFeatureSettingsAttribute"))
		featureKeys.typ = objc.Retain(constant("NSFontFeatureTypeIdentifierKey", "CTFeatureTypeIdentifier"))
		featureKeys.selector = objc.Retain(constant("NSFontFeatureSelectorIdentifierKey", "CTFeatureSelectorIdentifier"))
	}

	feature := objc.Msg(objc.Cls("NSMutableDictionary"), "dictionary")
	objc.MsgIDs(feature, "setObject:forKey:", objc.Number(numberSpacingType), featureKeys.typ)
	objc.MsgIDs(feature, "setObject:forKey:", objc.Number(monospacedNumbersSelector), featureKeys.selector)

	attrs := objc.MsgIDs(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", objc.Array(feature), featureKeys.settings)

	desc := objc.MsgIDs(objc.Msg(font, "fontDescriptor"), "fontDescriptorByAddingAttributes:", attrs)
	if desc == objc.Nil {
		return font
	}

	if f := objc.Msg(objc.Cls("NSFont"), "fontWithDescriptor:size:", desc, objc.Send[float64](font, "pointSize")); f != objc.Nil {
		return f
	}

	return font
}

// hasFixedDigits measures the digits 0–9 with the {NSFont: font}
// dictionary attrs, as drawn (a font without digit glyphs draws them in a
// fallback font), and reports whether all ten have one width.
func hasFixedDigits(attrs objc.ID) bool {
	lo, hi := math.Inf(1), math.Inf(-1)

	for d := '0'; d <= '9'; d++ {
		w := objc.Send[Size](objc.String(string(d)), "sizeWithAttributes:", attrs).Width
		lo, hi = min(lo, w), max(hi, w)
	}

	return hi > 0 && hi-lo <= digitWidthTolerance
}

// FontFamily describes an installed font family.
type FontFamily struct {
	Name string
	// Monospaced: every glyph has one width.
	Monospaced bool
	// FixedDigits: the digits 0–9 have one width (asking for the font's
	// fixed-width digits when it has them), so numbers line up.
	FixedDigits bool
}

// The family list. Describing a family loads its font file: about 110 ms
// for the 180 families of a stock Mac, and close to a second while the
// system's font cache is cold, as on the first launch after a restart. So
// the list is built on the main loop in slices of scanSliceBudget, and
// callers get the last complete list until a new one is ready.

// scanSliceBudget is how long one slice of a family scan may run before it
// yields to the main loop (at least one family per slice).
const scanSliceBudget = 8 * time.Millisecond

// familyScan is the font family list and its scan (main thread only).
var familyScan struct {
	// list is the last complete list (nil before the first scan ends).
	list []FontFamily
	// names are the families the running scan describes, next the first
	// not yet described, found what it described so far.
	names []string
	next  int
	found []FontFamily
	// waiters run with the list when the running scan ends.
	waiters []func([]FontFamily)
	running bool
}

// FontFamilies returns the last complete list of installed font families
// a user can name, sorted by name, and whether there is one yet (see
// ScanFontFamilies). Main thread only.
func FontFamilies() ([]FontFamily, bool) {
	return slices.Clone(familyScan.list), familyScan.list != nil
}

// ScanFontFamilies lists the installed font families again, a slice at a
// time on the main loop, then calls done with the list (when done is not
// nil). Families whose names start with "." are the system's private ones
// and are left out; past maxFontFamilies the rest are left out. A call
// while a scan runs joins it. Main thread only.
func ScanFontFamilies(done func([]FontFamily)) {
	if done != nil {
		familyScan.waiters = append(familyScan.waiters, done)
	}

	if familyScan.running {
		return
	}

	familyScan.running = true
	familyScan.next, familyScan.found = 0, nil

	objc.WithPool(func() {
		fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")
		familyScan.names = familyNames(objc.ArrayItems(objc.Msg(fm, "availableFontFamilies")), maxFontFamilies)
	})

	objc.Main(scanFamilySlice)
}

// familyNames returns the public family names among names, at most limit.
func familyNames(names []objc.ID, limit int) []string {
	out := make([]string, 0, min(len(names), limit))

	for _, n := range names {
		if len(out) >= limit {
			break
		}

		if name := objc.GoString(n); name != "" && !strings.HasPrefix(name, ".") {
			out = append(out, name)
		}
	}

	return out
}

// scanFamilySlice describes families for up to scanSliceBudget, then
// schedules the next slice or, when all are described, ends the scan.
func scanFamilySlice() {
	deadline := time.Now().Add(scanSliceBudget)

	objc.WithPool(func() {
		fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")

		for familyScan.next < len(familyScan.names) {
			name := familyScan.names[familyScan.next]
			familyScan.next++

			if f, ok := describeFamily(fm, name); ok {
				familyScan.found = append(familyScan.found, f)
			}

			if time.Now().After(deadline) {
				break
			}
		}
	})

	if familyScan.next < len(familyScan.names) {
		objc.Main(scanFamilySlice)

		return
	}

	list := familyScan.found
	slices.SortFunc(list, func(a, b FontFamily) int { return strings.Compare(a.Name, b.Name) })

	familyScan.list, familyScan.found, familyScan.names = list, nil, nil
	familyScan.running = false

	waiters := familyScan.waiters
	familyScan.waiters = nil

	for _, w := range waiters {
		w(slices.Clone(list))
	}
}

// describeFamily measures family name as a grid draws it (autoreleased
// objects: call inside a pool); ok is false when no font of it loads.
func describeFamily(fm objc.ID, name string) (FontFamily, bool) {
	f := familyFont(fm, name, 0, familyProbeSize)
	if f == objc.Nil {
		return FontFamily{}, false
	}

	fixed := hasFixedDigits(fontAttributesAutoreleased(withFixedDigits(f)))

	return FontFamily{Name: name, Monospaced: objc.Send[bool](f, "isFixedPitch"), FixedDigits: fixed}, true
}

// fontAttributesAutoreleased returns an autoreleased {NSFont: font}
// dictionary.
func fontAttributesAutoreleased(font objc.ID) objc.ID {
	attrKey, _ := attributeKeys()

	return objc.MsgIDs(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", font, attrKey)
}

// RefreshGridFonts drops the cached cell fonts, so a family installed
// since it was last asked for is found. Tables redraw with new fonts when
// they next fill their cells. Main thread only.
func RefreshGridFonts() { releaseFontSets() }

// FontInstalled reports whether a font family is installed ("" is not).
// Main thread only.
func FontInstalled(family string) bool {
	if family == "" {
		return false
	}

	var ok bool

	objc.WithPool(func() {
		fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")
		ok = familyFont(fm, family, 0, familyProbeSize) != objc.Nil
	})

	return ok
}

// GridFontStatus reports whether family is installed and whether its grid
// font has digits of one width ("" is the system's grid font). Main thread
// only.
func GridFontStatus(family string) (installed, fixedDigits bool) {
	fs := fontsAt(family, gridFontSize)

	return fs.installed, fs.fixedDigits
}
