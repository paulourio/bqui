//go:build darwin

package appkit

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/objc"
)

// TestLocaleAndTimeZoneObservers posts Foundation's own notification
// constants: each observer runs once, for its notification only.
func TestLocaleAndTimeZoneObservers(t *testing.T) {
	locale, zone := make(chan struct{}, 4), make(chan struct{}, 4)

	var owner objc.ID

	onMain(t, func() {
		owner = objc.Retain(objc.New("NSObject"))

		if err := OnLocaleChange(owner, func() { locale <- struct{}{} }); err != nil {
			t.Error(err)
		}

		if err := OnTimeZoneChange(owner, func() { zone <- struct{}{} }); err != nil {
			t.Error(err)
		}
	})

	defer onMain(t, func() { objc.Release(owner) })

	post := func(constant string) {
		onMain(t, func() {
			name, err := objc.Const(objc.Foundation, constant)
			if err != nil {
				t.Error(err)

				return
			}

			center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
			objc.Msg(center, "postNotificationName:object:", name, objc.Nil)
		})
	}

	wait := func(label string, ch chan struct{}) {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Errorf("%s observer not called", label)
		}
	}

	post(localeChanged)
	wait("locale", locale)
	post(timeZoneChanged)
	wait("time zone", zone)

	if len(locale) != 0 || len(zone) != 0 {
		t.Errorf("extra calls: locale %d, time zone %d", len(locale), len(zone))
	}

	if SystemTimeZone() == nil {
		t.Error("no system time zone")
	}
}

// appKitFormat is what an NSNumberFormatter of style in locale id writes
// for v (currency in BRL; decimal with two fraction digits).
func appKitFormat(id string, style uint64, v float64) string {
	var out string

	objc.WithPool(func() {
		f := objc.Msg(objc.New("NSNumberFormatter"), "autorelease")
		objc.Msg(f, "setFormatterBehavior:", formatterBehavior)
		objc.Msg(f, "setLocale:", objc.Msg(objc.Cls("NSLocale"), "localeWithLocaleIdentifier:", objc.String(id)))
		objc.Msg(f, "setNumberStyle:", style)

		if style == numberStyleCurrency {
			objc.Msg(f, "setCurrencyCode:", objc.String(currencyCode))
		} else {
			objc.Msg(f, "setMinimumFractionDigits:", uint64(2))
			objc.Msg(f, "setMaximumFractionDigits:", uint64(2))
		}

		num := objc.Msg(objc.Cls("NSNumber"), "numberWithDouble:", v)
		out = objc.GoString(objc.Msg(f, "stringFromNumber:", num))
	})

	return out
}

// checkLocaleAgainstAppKit compares numfmt in loc with AppKit's own
// formatting in locale id; it returns the mismatches.
func checkLocaleAgainstAppKit(id string, loc numfmt.Locale) []string {
	var bad []string

	for _, v := range []float64{0, 1234.5, -1234.5, 1e9} {
		for _, c := range []struct {
			style uint64
			spec  numfmt.Spec
		}{
			{numberStyleCurrency, numfmt.Currency("R$")},
			{numberStyleDecimal, numfmt.Number().WithDecimals(2)},
		} {
			want := appKitFormat(id, c.style, v)

			got, err := c.spec.FormatIn(loc, numfmt.Float(v))
			if err != nil || got != want {
				bad = append(bad, id+": "+c.spec.String()+": got "+got+", AppKit "+want)
			}
		}
	}

	return bad
}

// TestNumberLocaleMatchesAppKit reads five locales and formats amounts
// and numbers in them: the text equals NSNumberFormatter's.
func TestNumberLocaleMatchesAppKit(t *testing.T) {
	onMain(t, func() {
		for _, id := range []string{"en_US", "pt_BR", "de_DE", "fr_FR", "hi_IN"} {
			loc, err := NumberLocale(id)
			if err != nil {
				t.Errorf("%s: %v", id, err)

				continue
			}

			for _, m := range checkLocaleAgainstAppKit(id, loc) {
				t.Error(m)
			}
		}

		if _, err := NumberLocale(""); err != nil {
			t.Errorf("current locale: %v", err)
		}
	})
}

// TestNumberLocaleNegativeControl formats pt_BR values with en-US
// separators: the comparison must catch it.
func TestNumberLocaleNegativeControl(t *testing.T) {
	onMain(t, func() {
		if bad := checkLocaleAgainstAppKit("pt_BR", numfmt.EnUS); len(bad) == 0 {
			t.Error("en-US separators passed for pt_BR")
		}
	})
}

// appKitDate is what an NSDateFormatter in locale id, in UTC, writes for
// t in the medium date and time styles (NSDateFormatterNoStyle drops one).
func appKitDate(id string, date, clock uint64, t time.Time) string {
	var out string

	objc.WithPool(func() {
		f := objc.Msg(objc.New("NSDateFormatter"), "autorelease")
		objc.Msg(f, "setLocale:", objc.Msg(objc.Cls("NSLocale"), "localeWithLocaleIdentifier:", objc.String(id)))
		objc.Msg(f, "setTimeZone:", objc.Msg(objc.Cls("NSTimeZone"), "timeZoneWithName:", objc.String("UTC")))
		objc.Msg(f, "setDateStyle:", date)
		objc.Msg(f, "setTimeStyle:", clock)

		d := objc.Msg(objc.Cls("NSDate"), "dateWithTimeIntervalSince1970:", float64(t.Unix()))
		out = objc.GoString(objc.Msg(f, "stringFromDate:", d))
	})

	return out
}

// TestDateStyleMatchesAppKit reads the medium style of locales with Latin
// digits and writes dates in them: the text equals NSDateFormatter's, in
// the morning and the afternoon (AM/PM, 12- and 24-hour clocks).
func TestDateStyleMatchesAppKit(t *testing.T) {
	onMain(t, func() {
		for _, id := range []string{"en_US", "en_GB", "pt_BR", "de_DE", "fr_FR", "es_ES", "ja_JP", "zh_CN", "ko_KR"} {
			st, err := DateStyle(id)
			if err != nil {
				t.Errorf("%s: %v", id, err)

				continue
			}

			for _, ts := range []time.Time{
				time.Date(2024, 3, 5, 14, 7, 9, 0, time.UTC),
				time.Date(2024, 11, 30, 0, 5, 0, 0, time.UTC),
			} {
				for _, c := range []struct {
					p           datefmt.Pattern
					date, clock uint64
				}{
					{st.Date, dateStyleMedium, dateStyleNone},
					{st.Time, dateStyleNone, dateStyleMedium},
					{st.DateTime, dateStyleMedium, dateStyleMedium},
				} {
					if got, want := c.p.Format(ts, &st.Names), appKitDate(id, c.date, c.clock, ts); got != want {
						t.Errorf("%s %v: got %q, AppKit %q", id, ts, got, want)
					}
				}
			}
		}

		if _, err := DateStyle(""); err != nil {
			t.Errorf("current locale: %v", err)
		}
	})
}
