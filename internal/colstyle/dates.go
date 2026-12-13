package colstyle

import (
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/results"
)

// saoPaulo loads America/Sao_Paulo once, from the host's zone database
// (macOS always has it).
var saoPaulo = sync.OnceValues(func() (*time.Location, error) {
	return time.LoadLocation(string(ZoneSaoPaulo))
})

// The fixed forms of the Date & Time formats. The Brazilian ones always
// use pt-BR names, whatever the Mac's region.
var (
	patDate      = datefmt.MustCompile("yyyy-MM-dd")
	patSeconds   = datefmt.MustCompile("yyyy-MM-dd HH:mm:ss")
	patClock     = datefmt.MustCompile("HH:mm:ss")
	patMonth     = datefmt.MustCompile("yyyy-MM")
	patMonthName = datefmt.MustCompile("MMM, yyyy")
	patBR        = datefmt.MustCompile("dd/MM/yyyy HH:mm:ss")
	patBRDate    = datefmt.MustCompile("dd/MM/yyyy")
	patBRExt     = datefmt.MustCompile("d 'de' MMMM 'de' yyyy, HH:mm")
	patBRExtDate = datefmt.MustCompile("d 'de' MMMM 'de' yyyy")
	patBRMonth   = datefmt.MustCompile("MMM/yyyy")
)

// location is the time zone z stands for; false when it is not loaded.
func (fm Formatter) location(z Zone) (*time.Location, bool) {
	switch z {
	case ZoneSaoPaulo:
		return fm.saoPaulo, fm.saoPaulo != nil
	case ZoneLocal:
		if fm.zone == nil {
			return time.Local, true // the zero Formatter
		}

		return fm.zone, true
	default:
		return time.UTC, true
	}
}

// timeOf reads v, a value of a column of type typ: a TIMESTAMP moved to
// zone z, or DATE, DATETIME and TIME text as a zone-less time in UTC.
func (fm Formatter) timeOf(z Zone, typ string, v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		if typ != results.TypeTimestamp {
			return time.Time{}, false
		}

		loc, ok := fm.location(z)
		if !ok {
			return time.Time{}, false
		}

		return x.In(loc), true
	case string:
		return results.ParseCivil(typ, x)
	}

	return time.Time{}, false
}

// zonedRaw writes a TIMESTAMP as the raw text does, in zone z and with
// the zone's abbreviation: "2024-03-05 11:07:09.250000 -03".
func (fm Formatter) zonedRaw(z Zone, v any) (string, bool) {
	t, ok := fm.timeOf(z, results.TypeTimestamp, v)
	if !ok {
		return "", false
	}

	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02 15:04:05 MST"), true
	}

	return t.Format("2006-01-02 15:04:05.000000 MST"), true
}

// dateText writes a Date & Time format. A TIMESTAMP form that shows a
// time of day ends with its zone ("UTC", "-03"); the date-only forms
// cannot, and the column title's tooltip names the zone instead.
func (fm Formatter) dateText(f Format, typ string, v any) (string, bool) {
	t, ok := fm.timeOf(f.Zone, typ, v)
	if !ok {
		return "", false
	}

	var (
		p     datefmt.Pattern
		names = &datefmt.English
		clock = typ != results.TypeDate // the form writes a time of day
		mac   = fm.dates.OrEnUS()       // the zero Formatter has no style
	)

	switch f.Kind {
	case FormatDate:
		p, clock = patDate, false
	case FormatSeconds:
		p = patSeconds
		if typ == results.TypeTime {
			p = patClock
		}
	case FormatMonth:
		p, clock = patMonth, false
	case FormatMonthName:
		p, clock = patMonthName, false
	case FormatISO:
		return iso(typ, t), true
	case FormatMacStyle:
		p, names = macPattern(mac, typ), &mac.Names
		clock = clock && !p.HasZone()
	case FormatMacDate:
		p, names, clock = mac.Date, &mac.Names, false
	case FormatBrazilian:
		p, names = patBR, &datefmt.Portuguese
		if !clock {
			p = patBRDate
		}
	case FormatBRDate:
		p, names, clock = patBRDate, &datefmt.Portuguese, false
	case FormatBRExtended:
		p, names = patBRExt, &datefmt.Portuguese
		if !clock {
			p = patBRExtDate
		}
	case FormatBRExtDate:
		p, names, clock = patBRExtDate, &datefmt.Portuguese, false
	case FormatBRMonth:
		p, names, clock = patBRMonth, &datefmt.Portuguese, false
	case FormatRelative:
		return fm.relative(typ, t), true
	default:
		return "", false
	}

	var buf [64]byte
	b := p.Append(buf[:0], t, names)
	if clock && typ == results.TypeTimestamp {
		b = append(b, ' ')
		b = t.AppendFormat(b, "MST")
	}

	return string(b), true
}

// macPattern is the Mac's medium style for a column of type typ.
func macPattern(mac datefmt.Style, typ string) datefmt.Pattern {
	switch typ {
	case results.TypeDate:
		return mac.Date
	case results.TypeTime:
		return mac.Time
	default:
		return mac.DateTime
	}
}

// iso writes ISO 8601 with the fraction's trailing zeros dropped; a
// TIMESTAMP ends with its offset ("Z" in UTC).
func iso(typ string, t time.Time) string {
	switch typ {
	case results.TypeTime:
		return t.Format("15:04:05.999999")
	case results.TypeDatetime:
		return t.Format("2006-01-02T15:04:05.999999")
	default:
		return t.Format("2006-01-02T15:04:05.999999Z07:00")
	}
}

// relative writes how long ago a TIMESTAMP was, or how many days a DATE
// is from today in the Mac's zone.
func (fm Formatter) relative(typ string, t time.Time) string {
	now := time.Now
	if fm.now != nil {
		now = fm.now
	}

	if typ == results.TypeDate {
		today, _ := fm.location(ZoneLocal)

		return datefmt.RelativeDays(datefmt.DaysBetween(now().In(today), t))
	}

	return datefmt.Relative(t, now())
}
