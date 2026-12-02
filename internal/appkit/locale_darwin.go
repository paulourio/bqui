//go:build darwin

package appkit

import (
	"fmt"
	"time"

	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/objc"
)

const (
	numberStyleDecimal  = uint64(1) // NSNumberFormatterDecimalStyle
	numberStyleCurrency = uint64(2) // NSNumberFormatterCurrencyStyle
	formatterBehavior   = uint64(1040)
	// currencyCode is the currency whose layout NumberLocale reads; the
	// symbol written in it comes from [ui.usage] currency_symbol (colstyle).
	currencyCode = "BRL"
)

// NumberLocale reads how the Mac writes numbers in locale id ("" for the
// user's current locale): NSLocale's separators and grouping, and the
// layout an NSNumberFormatter gives BRL amounts. It returns numfmt.EnUS
// and an error when AppKit's answer cannot be read.
func NumberLocale(id string) (numfmt.Locale, error) {
	var (
		loc numfmt.Locale
		err error
	)

	objc.WithPool(func() {
		nsLoc := objc.Msg(objc.Cls("NSLocale"), "currentLocale")
		if id != "" {
			nsLoc = objc.Msg(objc.Cls("NSLocale"), "localeWithLocaleIdentifier:", objc.String(id))
		}

		dec := objc.Msg(objc.New("NSNumberFormatter"), "autorelease")
		objc.Msg(dec, "setFormatterBehavior:", formatterBehavior)
		objc.Msg(dec, "setLocale:", nsLoc)
		objc.Msg(dec, "setNumberStyle:", numberStyleDecimal)

		cur := objc.Msg(objc.New("NSNumberFormatter"), "autorelease")
		objc.Msg(cur, "setFormatterBehavior:", formatterBehavior)
		objc.Msg(cur, "setLocale:", nsLoc)
		objc.Msg(cur, "setNumberStyle:", numberStyleCurrency)
		objc.Msg(cur, "setCurrencyCode:", objc.String(currencyCode))

		loc, err = numfmt.ParseLocale(
			objc.GoString(objc.Msg(dec, "decimalSeparator")),
			objc.GoString(objc.Msg(dec, "groupingSeparator")),
			objc.GoString(objc.Msg(cur, "positiveFormat")),
			objc.GoString(objc.Msg(cur, "negativeFormat")),
		)
	})

	if err != nil {
		return numfmt.EnUS, fmt.Errorf("number locale %q: %w", id, err)
	}

	return loc, nil
}

// Notification names, read from Foundation's exported constants (their
// values are not their symbol names).
const (
	localeChanged   = "NSCurrentLocaleDidChangeNotification"
	timeZoneChanged = "NSSystemTimeZoneDidChangeNotification"
)

// OnLocaleChange calls fn (main thread) when the user changes the Mac's
// region settings, for as long as owner lives. The error says the
// notification could not be found; fn then never runs.
func OnLocaleChange(owner objc.ID, fn func()) error {
	return observe(owner, localeChanged, fn)
}

// OnTimeZoneChange calls fn (main thread) when the Mac's time zone
// changes, for as long as owner lives.
func OnTimeZoneChange(owner objc.ID, fn func()) error {
	return observe(owner, timeZoneChanged, fn)
}

func observe(owner objc.ID, constant string, fn func()) error {
	name, err := objc.Const(objc.Foundation, constant)
	if err != nil || name == objc.Nil {
		return fmt.Errorf("observe %s: %w", constant, err)
	}

	target := objc.TargetFor(owner, func(objc.ID) { objc.Main(fn) })
	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	objc.Msg(center, "addObserver:selector:name:object:", target, objc.Sel(objc.ActionSelector), name, objc.Nil)

	return nil
}

// SystemTimeZone is the Mac's current time zone (NSTimeZone, re-read from
// the system), or time.Local when Go does not know its name.
func SystemTimeZone() *time.Location {
	var name string

	objc.WithPool(func() {
		objc.Msg(objc.Cls("NSTimeZone"), "resetSystemTimeZone")
		name = objc.GoString(objc.Msg(objc.Msg(objc.Cls("NSTimeZone"), "systemTimeZone"), "name"))
	})

	if loc, err := time.LoadLocation(name); err == nil && name != "" {
		return loc
	}

	return time.Local
}
