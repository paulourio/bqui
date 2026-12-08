package colstyle

import (
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// macPtBR is a Brazilian Mac's medium style, CLDR's short months with
// their dots.
func macPtBR(t testing.TB) datefmt.Style {
	t.Helper()

	names := datefmt.Portuguese
	for i, m := range names.ShortMonths {
		names.ShortMonths[i] = m + "."
	}

	st, err := datefmt.NewStyle("d 'de' MMM 'de' y", "HH:mm:ss", "d 'de' MMM 'de' y HH:mm:ss", names)
	if err != nil {
		t.Fatal(err)
	}

	return st
}

// dateFormatter writes en-US on a Mac in New York (so Local differs from
// São Paulo), with Relative measured from now.
func dateFormatter(t testing.TB, now time.Time) Formatter {
	t.Helper()

	fm, err := NewFormatter(numfmt.EnUS, datefmt.Style{}, mustLocation(t, "America/New_York"), DefaultCurrencySymbol)
	if err != nil {
		t.Fatal(err)
	}

	return fm.WithClock(func() time.Time { return now })
}

// TestDateFormats checks every Date & Time format on every type it
// suits, in UTC, São Paulo and the Mac's zone.
func TestDateFormats(t *testing.T) {
	t.Parallel()

	now := time.Date(2024, 3, 7, 12, 0, 0, 0, time.UTC)
	fm := dateFormatter(t, now)

	ts := time.Date(2024, 3, 5, 14, 7, 9, 250_000_000, time.UTC)
	early := time.Date(2024, 3, 1, 1, 30, 0, 0, time.UTC) // still February in the Americas

	const (
		dt   = "2024-03-05T14:07:09.250000"
		date = "2024-03-05"
		tod  = "14:07:09.250000"
	)

	utc := func(k FormatKind) Format { return Format{Kind: k} }
	sp := func(k FormatKind) Format { return Format{Kind: k, Zone: ZoneSaoPaulo} }
	local := func(k FormatKind) Format { return Format{Kind: k, Zone: ZoneLocal} }

	cases := []struct {
		f    Format
		typ  string
		v    any
		want string
	}{
		// TIMESTAMP: a form with a time of day names its zone.
		{utc(FormatDate), results.TypeTimestamp, ts, "2024-03-05"},
		{sp(FormatDate), results.TypeTimestamp, early, "2024-02-29"},
		{utc(FormatDate), results.TypeTimestamp, early, "2024-03-01"},
		{utc(FormatSeconds), results.TypeTimestamp, ts, "2024-03-05 14:07:09 UTC"},
		{sp(FormatSeconds), results.TypeTimestamp, ts, "2024-03-05 11:07:09 -03"},
		{local(FormatSeconds), results.TypeTimestamp, ts, "2024-03-05 09:07:09 EST"},
		{utc(FormatSeconds), results.TypeTimestamp, time.Date(2024, 12, 31, 23, 59, 59, 999_999_000, time.UTC), "2024-12-31 23:59:59 UTC"},
		{utc(FormatMonth), results.TypeTimestamp, ts, "2024-03"},
		{sp(FormatMonth), results.TypeTimestamp, early, "2024-02"},
		{utc(FormatMonthName), results.TypeTimestamp, ts, "Mar, 2024"},
		{local(FormatMonthName), results.TypeTimestamp, early, "Feb, 2024"},
		{utc(FormatISO), results.TypeTimestamp, ts, "2024-03-05T14:07:09.25Z"},
		{utc(FormatISO), results.TypeTimestamp, early, "2024-03-01T01:30:00Z"},
		{sp(FormatISO), results.TypeTimestamp, ts, "2024-03-05T11:07:09.25-03:00"},
		{utc(FormatMacStyle), results.TypeTimestamp, ts, "Mar 5, 2024 at 2:07:09 PM UTC"},
		{sp(FormatMacStyle), results.TypeTimestamp, ts, "Mar 5, 2024 at 11:07:09 AM -03"},
		{utc(FormatMacDate), results.TypeTimestamp, ts, "Mar 5, 2024"},
		{utc(FormatBrazilian), results.TypeTimestamp, ts, "05/03/2024 14:07:09 UTC"},
		{sp(FormatBrazilian), results.TypeTimestamp, ts, "05/03/2024 11:07:09 -03"},
		{sp(FormatBRDate), results.TypeTimestamp, early, "29/02/2024"},
		{utc(FormatBRExtended), results.TypeTimestamp, ts, "5 de março de 2024, 14:07 UTC"},
		{sp(FormatBRExtended), results.TypeTimestamp, ts, "5 de março de 2024, 11:07 -03"},
		{utc(FormatBRExtDate), results.TypeTimestamp, ts, "5 de março de 2024"},
		{utc(FormatBRMonth), results.TypeTimestamp, ts, "mar/2024"},
		{sp(FormatBRMonth), results.TypeTimestamp, early, "fev/2024"},
		{utc(FormatRelative), results.TypeTimestamp, ts, "1 day ago"},
		{sp(FormatRelative), results.TypeTimestamp, ts, "1 day ago"}, // an instant: the zone changes nothing
		{utc(FormatRelative), results.TypeTimestamp, now.Add(-3 * time.Hour), "3 h ago"},
		{utc(FormatRelative), results.TypeTimestamp, now.Add(90 * time.Minute), "in 1 h"},
		// The raw text in another zone, also under a kind that does not
		// suit TIMESTAMP (a saved style of a column that changed type).
		{Format{Zone: ZoneSaoPaulo}, results.TypeTimestamp, ts, "2024-03-05 11:07:09.250000 -03"},
		{Format{Zone: ZoneLocal}, results.TypeTimestamp, early, "2024-02-29 20:30:00 EST"},
		{Format{Kind: FormatCurrency, Zone: ZoneSaoPaulo}, results.TypeTimestamp, ts, "2024-03-05 11:07:09.250000 -03"},

		// DATETIME has no zone: none is written, and Zone is ignored.
		{utc(FormatDate), results.TypeDatetime, dt, "2024-03-05"},
		{sp(FormatSeconds), results.TypeDatetime, dt, "2024-03-05 14:07:09"},
		{utc(FormatSeconds), results.TypeDatetime, "2024-03-05 14:07:09", "2024-03-05 14:07:09"},
		{utc(FormatMonth), results.TypeDatetime, dt, "2024-03"},
		{utc(FormatMonthName), results.TypeDatetime, dt, "Mar, 2024"},
		{utc(FormatISO), results.TypeDatetime, dt, "2024-03-05T14:07:09.25"},
		{utc(FormatMacStyle), results.TypeDatetime, dt, "Mar 5, 2024 at 2:07:09 PM"},
		{utc(FormatMacDate), results.TypeDatetime, dt, "Mar 5, 2024"},
		{utc(FormatBrazilian), results.TypeDatetime, dt, "05/03/2024 14:07:09"},
		{utc(FormatBRDate), results.TypeDatetime, dt, "05/03/2024"},
		{utc(FormatBRExtended), results.TypeDatetime, dt, "5 de março de 2024, 14:07"},
		{utc(FormatBRExtDate), results.TypeDatetime, dt, "5 de março de 2024"},
		{utc(FormatBRMonth), results.TypeDatetime, dt, "mar/2024"},

		// DATE: the full forms write the date alone.
		{utc(FormatMonth), results.TypeDate, date, "2024-03"},
		{utc(FormatMonthName), results.TypeDate, date, "Mar, 2024"},
		{utc(FormatMacStyle), results.TypeDate, date, "Mar 5, 2024"},
		{utc(FormatBrazilian), results.TypeDate, date, "05/03/2024"},
		{utc(FormatBrazilian), results.TypeDate, "0001-01-01", "01/01/0001"},
		{utc(FormatBRExtended), results.TypeDate, date, "5 de março de 2024"},
		{utc(FormatBRMonth), results.TypeDate, "2024-12-31", "dez/2024"},
		{utc(FormatRelative), results.TypeDate, date, "2 days ago"},
		{utc(FormatRelative), results.TypeDate, "2024-03-07", "today"},
		{utc(FormatRelative), results.TypeDate, "2024-03-08", "tomorrow"},
		{utc(FormatRelative), results.TypeDate, "2023-03-07", "1 year ago"},

		// TIME.
		{utc(FormatSeconds), results.TypeTime, tod, "14:07:09"},
		{utc(FormatISO), results.TypeTime, tod, "14:07:09.25"},
		{utc(FormatISO), results.TypeTime, "14:07:09", "14:07:09"},
		{utc(FormatMacStyle), results.TypeTime, tod, "2:07:09 PM"},
	}

	for _, c := range cases {
		got, ok := fm.Text(c.f, c.typ, c.v)
		if !ok || got != c.want {
			t.Errorf("%s/%q %s %v: got %q, %v; want %q", c.f.Kind, c.f.Zone, c.typ, c.v, got, ok, c.want)
		}
	}
}

// TestDateRelativeToday counts a DATE's days from today on the Mac's
// calendar, not UTC's.
func TestDateRelativeToday(t *testing.T) {
	t.Parallel()

	// 03:00 UTC on the 7th is 22:00 on the 6th in New York.
	fm := dateFormatter(t, time.Date(2024, 3, 7, 3, 0, 0, 0, time.UTC))

	if got, _ := fm.Text(Format{Kind: FormatRelative}, results.TypeDate, "2024-03-06"); got != "today" {
		t.Errorf("got %q, want today", got)
	}
}

// TestDateFormatsRegion: Mac Style follows the Mac's region; the Brazilian
// forms are pt-BR on any Mac, and Month (Name) is English on any Mac.
func TestDateFormatsRegion(t *testing.T) {
	t.Parallel()

	enUS, ptBR := formatters(t)
	ts := time.Date(2024, 3, 5, 14, 7, 9, 0, time.UTC)

	cases := []struct {
		f      Format
		typ    string
		v      any
		en, br string
	}{
		{Format{Kind: FormatMacStyle}, results.TypeTimestamp, ts, "Mar 5, 2024 at 2:07:09 PM UTC", "5 de mar. de 2024 14:07:09 UTC"},
		{Format{Kind: FormatMacStyle}, results.TypeTime, "14:07:09", "2:07:09 PM", "14:07:09"},
		{Format{Kind: FormatMacDate}, results.TypeDatetime, "2024-03-05T14:07:09", "Mar 5, 2024", "5 de mar. de 2024"},
		{Format{Kind: FormatBRExtended}, results.TypeDate, "2024-03-05", "5 de março de 2024", "5 de março de 2024"},
		{Format{Kind: FormatBRMonth}, results.TypeDate, "2024-03-05", "mar/2024", "mar/2024"},
		{Format{Kind: FormatMonthName}, results.TypeDate, "2024-03-05", "Mar, 2024", "Mar, 2024"},
	}

	for _, c := range cases {
		for _, side := range []struct {
			fm   Formatter
			want string
		}{{enUS, c.en}, {ptBR, c.br}} {
			if got, ok := side.fm.Text(c.f, c.typ, c.v); !ok || got != side.want {
				t.Errorf("%s %s: got %q, %v; want %q", c.f.Kind, c.typ, got, ok, side.want)
			}
		}
	}
}

// TestMacStyleWithZone: a Mac style that writes a zone itself gets no
// second one.
func TestMacStyleWithZone(t *testing.T) {
	t.Parallel()

	st, err := datefmt.NewStyle("MMM d, y", "h:mm a z", "MMM d, y h:mm a z", datefmt.English)
	if err != nil {
		t.Fatal(err)
	}

	fm, err := NewFormatter(numfmt.EnUS, st, time.UTC, DefaultCurrencySymbol)
	if err != nil {
		t.Fatal(err)
	}

	got, _ := fm.Text(Format{Kind: FormatMacStyle, Zone: ZoneSaoPaulo}, results.TypeTimestamp, time.Date(2024, 3, 5, 14, 7, 0, 0, time.UTC))
	if got != "Mar 5, 2024 11:07 AM -03" {
		t.Errorf("got %q", got)
	}
}

func TestShows(t *testing.T) {
	t.Parallel()

	cases := []struct {
		f    Format
		typ  string
		want bool
	}{
		{Format{}, results.TypeTimestamp, false},
		{Format{Zone: ZoneUTC}, results.TypeTimestamp, false},
		{Format{Zone: ZoneLocal}, results.TypeTimestamp, true},
		{Format{Zone: ZoneLocal}, results.TypeDatetime, false}, // no zone to move
		{Format{Kind: FormatDate}, results.TypeDate, false},    // already the raw text
		{Format{Kind: FormatBRDate}, results.TypeDatetime, true},
		{Format{Kind: FormatNumber}, results.TypeTimestamp, false},
		{Format{Kind: FormatNumber, Zone: ZoneSaoPaulo}, results.TypeTimestamp, true},
	}

	for _, c := range cases {
		if got := Shows(c.f, c.typ); got != c.want {
			t.Errorf("Shows(%+v, %s) = %v", c.f, c.typ, got)
		}
	}
}

// TestSections lists the Format menu per type: only the formats that
// change the column's text, numbers and dates never mixed.
func TestSections(t *testing.T) {
	t.Parallel()

	numbers := []FormatKind{FormatBytes, FormatCurrency, FormatShortCurrency, FormatQuantity, FormatPercent, FormatSI, FormatNumber}

	want := map[string][][]FormatKind{
		results.TypeInt64: {
			append(slices.Clone(numbers), FormatYesNo, FormatDuration),
		},
		results.TypeFloat64: {
			append(slices.Clone(numbers), FormatRatio2, FormatRatio, FormatRatio4, FormatRatioFull, FormatDuration),
		},
		results.TypeBool:   {{FormatYesNo}},
		results.TypeString: nil,
		results.TypeJSON:   nil,
		results.TypeDate: {
			{FormatMonth, FormatMonthName},
			{FormatMacStyle},
			{FormatBrazilian, FormatBRExtended, FormatBRMonth},
			{FormatRelative},
		},
		results.TypeDatetime: {
			{FormatDate, FormatSeconds, FormatMonth, FormatMonthName, FormatISO},
			{FormatMacStyle, FormatMacDate},
			{FormatBrazilian, FormatBRDate, FormatBRExtended, FormatBRExtDate, FormatBRMonth},
		},
		results.TypeTimestamp: {
			{FormatDate, FormatSeconds, FormatMonth, FormatMonthName, FormatISO},
			{FormatMacStyle, FormatMacDate},
			{FormatBrazilian, FormatBRDate, FormatBRExtended, FormatBRExtDate, FormatBRMonth},
			{FormatRelative},
		},
		results.TypeTime: {
			{FormatSeconds, FormatISO},
			{FormatMacStyle},
		},
	}

	for typ, w := range want {
		got := Sections(typ)
		if len(got) != len(w) {
			t.Errorf("%s: %v, want %v", typ, got, w)

			continue
		}

		for i := range w {
			if !slices.Equal(got[i], w[i]) {
				t.Errorf("%s section %d: %v, want %v", typ, i, got[i], w[i])
			}
		}
	}
}
