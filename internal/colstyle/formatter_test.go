package colstyle

import (
	"math"
	"testing"
	"time"
	_ "time/tzdata" // the zones below, whatever the host has

	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

const nbsp = " "

func mustLocation(t testing.TB, name string) *time.Location {
	t.Helper()

	z, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}

	return z
}

func formatters(t testing.TB) (enUS, ptBR Formatter) {
	t.Helper()

	br, err := numfmt.ParseLocale(",", ".", "¤"+nbsp+"#,##0.00", "-¤"+nbsp+"#,##0.00")
	if err != nil {
		t.Fatal(err)
	}

	sp := mustLocation(t, "America/Sao_Paulo")

	enUS, err = NewFormatter(numfmt.EnUS, datefmt.Style{}, sp, "R$")
	if err != nil {
		t.Fatal(err)
	}

	ptBR, err = NewFormatter(br, macPtBR(t), sp, "R$")
	if err != nil {
		t.Fatal(err)
	}

	return enUS, ptBR
}

// TestFormatterFixedForms checks every fixed form's example in en-US and
// pt-BR.
func TestFormatterFixedForms(t *testing.T) {
	t.Parallel()

	enUS, ptBR := formatters(t)
	cases := []struct {
		kind       FormatKind
		prec       Precision
		typ        string
		v          any
		en, br     string
		unformated bool
	}{
		{kind: FormatBytes, typ: results.TypeInt64, v: int64(1572864), en: "1.5 MiB", br: "1,5 MiB"},
		{kind: FormatBytes, typ: results.TypeInt64, v: int64(512), en: "512 B", br: "512 B"},
		{kind: FormatCurrency, typ: results.TypeFloat64, v: 1234.5, en: "R$1,234.50", br: "R$" + nbsp + "1.234,50"},
		{kind: FormatCurrency, typ: results.TypeNumeric, v: "-1234.5", en: "-R$1,234.50", br: "-R$" + nbsp + "1.234,50"},
		{kind: FormatShortCurrency, typ: results.TypeFloat64, v: 500.75, en: "R$501", br: "R$" + nbsp + "501"},
		{kind: FormatShortCurrency, typ: results.TypeInt64, v: int64(1000), en: "R$1k", br: "R$" + nbsp + "1k"},
		{kind: FormatShortCurrency, typ: results.TypeFloat64, v: 1240.0, en: "R$1.2k", br: "R$" + nbsp + "1,2k"},
		{kind: FormatShortCurrency, typ: results.TypeNumeric, v: "-1500000", en: "-R$1.5M", br: "-R$" + nbsp + "1,5M"},
		{kind: FormatShortCurrency, typ: results.TypeInt64, v: int64(2340000000), en: "R$2.3B", br: "R$" + nbsp + "2,3B"},
		{kind: FormatShortCurrency, typ: results.TypeBigNumeric, v: "1250000000000", en: "R$1.3T", br: "R$" + nbsp + "1,3T"},
		{kind: FormatQuantity, typ: results.TypeFloat64, v: 1234.56, en: "1,235", br: "1.235"},
		{kind: FormatPercent, typ: results.TypeFloat64, v: 0.125, en: "12.5%", br: "12,5%"},
		{kind: FormatSI, typ: results.TypeInt64, v: int64(1234567), en: "1.23M", br: "1,23M"},
		{kind: FormatNumber, typ: results.TypeFloat64, v: 1234.5678, en: "1,234.57", br: "1.234,57"},
		{kind: FormatRatio, prec: Decimals(3), typ: results.TypeFloat64, v: 0.123456, en: "0.123", br: "0,123"},
		{kind: FormatRatio, prec: Decimals(3), typ: results.TypeNumeric, v: "12345.6789", en: "12345.679", br: "12345,679"},
		{kind: FormatRatio, prec: Decimals(2), typ: results.TypeFloat64, v: 0.123456, en: "0.12", br: "0,12"},
		{kind: FormatRatio, prec: Decimals(2), typ: results.TypeNumeric, v: "12345.6789", en: "12345.68", br: "12345,68"},
		{kind: FormatRatio, prec: Decimals(4), typ: results.TypeFloat64, v: 0.123456, en: "0.1235", br: "0,1235"},
		{kind: FormatRatio, prec: Decimals(4), typ: results.TypeFloat64, v: 0.5, en: "0.5000", br: "0,5000"},
		{kind: FormatRatio, typ: results.TypeFloat64, v: 0.1234567, en: "0.1234567", br: "0,1234567"},
		{kind: FormatRatio, typ: results.TypeFloat64, v: 12345.5, en: "12345.5", br: "12345,5"},
		{kind: FormatRatio, typ: results.TypeNumeric, v: "-12345.678900000", en: "-12345.6789", br: "-12345,6789"},
		{kind: FormatYesNo, typ: results.TypeBool, v: true, en: "Yes", br: "Yes"},
		{kind: FormatYesNo, typ: results.TypeBool, v: false, en: "No", br: "No"},
		{kind: FormatYesNo, typ: results.TypeInt64, v: int64(1), en: "Yes", br: "Yes"},
		{kind: FormatYesNo, typ: results.TypeInt64, v: int64(0), en: "No", br: "No"},
		{kind: FormatDuration, typ: results.TypeInt64, v: int64(3723000), en: "1h 02m 03s", br: "1h 02m 03s"},
		{kind: FormatDuration, typ: results.TypeFloat64, v: 4250.0, en: "4.25s", br: "4,25s"},
		// BIGNUMERIC with 38 decimals.
		{kind: FormatNumber, typ: results.TypeBigNumeric, v: "0.12345678901234567890123456789012345678", en: "0.12", br: "0,12"},
		{kind: FormatRatio, prec: Decimals(3), typ: results.TypeBigNumeric, v: "-0.12345678901234567890123456789012345678", en: "-0.123", br: "-0,123"},
		{
			kind: FormatRatio, typ: results.TypeBigNumeric, v: "-0.12345678901234567890123456789012345678",
			en: "-0.12345678901234567890123456789012345678", br: "-0,12345678901234567890123456789012345678",
		},
	}

	for _, c := range cases {
		for _, side := range []struct {
			fm   Formatter
			want string
		}{{enUS, c.en}, {ptBR, c.br}} {
			got, ok := side.fm.Text(Format{Kind: c.kind, Precision: c.prec}, c.typ, c.v)
			if !ok || got != side.want {
				t.Errorf("%s(p=%v) %s %v: got %q, %v; want %q", c.kind, c.prec, c.typ, c.v, got, ok, side.want)
			}
		}
	}
}

// TestFormatterRaw lists the values a format leaves raw.
func TestFormatterRaw(t *testing.T) {
	t.Parallel()

	enUS, _ := formatters(t)
	cases := []struct {
		kind FormatKind
		typ  string
		v    any
	}{
		{FormatDefault, results.TypeInt64, int64(1)},
		{FormatNumber, results.TypeInt64, nil},
		{FormatNumber, results.TypeFloat64, math.NaN()},
		{FormatNumber, results.TypeFloat64, math.Inf(1)},
		{FormatCurrency, results.TypeFloat64, math.Inf(-1)},
		{FormatShortCurrency, results.TypeFloat64, math.Inf(-1)},
		{FormatShortCurrency, results.TypeString, "1000"},
		{FormatYesNo, results.TypeInt64, int64(2)},
		{FormatYesNo, results.TypeInt64, int64(-1)},
		// Type mismatches: the value's Go type disagrees with the column.
		{FormatNumber, results.TypeFloat64, int64(3)},
		{FormatNumber, results.TypeInt64, 3.5},
		{FormatNumber, results.TypeNumeric, int64(3)},
		{FormatNumber, results.TypeNumeric, "not a number"},
		{FormatYesNo, results.TypeBool, int64(1)},
		{FormatYesNo, results.TypeInt64, true},
		{FormatDate, results.TypeTimestamp, "2024-01-02"},
		{FormatDate, results.TypeDatetime, "2024-13-01T00:00:00"},
		{FormatMonth, results.TypeDate, "yesterday"},
		{FormatSeconds, results.TypeTime, "14:07:09" + string(make([]byte, results.MaxCivilBytes))},
		// Formats that do not suit the column's type.
		{FormatNumber, results.TypeString, "12"},
		{FormatRatio, results.TypeInt64, int64(12)},
		{FormatDate, results.TypeDatetime, time.Now()},
		{FormatDate, results.TypeDate, "2024-03-05"},
		{FormatRelative, results.TypeDatetime, "2024-03-05T14:07:09"},
		{FormatBrazilian, results.TypeTime, "14:07:09"},
		{FormatSeconds, results.TypeString, "2024-03-05 14:07:09"},
		{FormatYesNo, results.TypeString, "true"},
		{"sparkline", results.TypeInt64, int64(1)},
		// numfmt's own bounds: a NUMERIC string over MaxDecimalBytes.
		{FormatNumber, results.TypeNumeric, "1" + string(make([]byte, numfmt.MaxDecimalBytes))},
	}

	for _, c := range cases {
		if got, ok := enUS.Text(Format{Kind: c.kind}, c.typ, c.v); ok {
			t.Errorf("%s %s %v: formatted as %q", c.kind, c.typ, c.v, got)
		}
	}
}

// TestFormatterLocalZoneDST shows a TIMESTAMP in the Mac's zone across
// both daylight-saving changes.
func TestFormatterLocalZoneDST(t *testing.T) {
	t.Parallel()

	fm, err := NewFormatter(numfmt.EnUS, datefmt.Style{}, mustLocation(t, "America/New_York"), DefaultCurrencySymbol)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[time.Time]string{
		time.Date(2024, 3, 10, 6, 59, 59, 0, time.UTC): "2024-03-10 01:59:59 EST",
		time.Date(2024, 3, 10, 7, 0, 0, 0, time.UTC):   "2024-03-10 03:00:00 EDT",
		time.Date(2024, 11, 3, 5, 30, 0, 0, time.UTC):  "2024-11-03 01:30:00 EDT",
		time.Date(2024, 11, 3, 6, 30, 0, 0, time.UTC):  "2024-11-03 01:30:00 EST",
	}

	for in, want := range cases {
		if got, ok := fm.Text(Format{Zone: ZoneLocal}, results.TypeTimestamp, in); !ok || got != want {
			t.Errorf("%v: got %q, want %q", in, got, want)
		}
	}
}

func TestNewFormatterFallback(t *testing.T) {
	t.Parallel()

	fm, err := NewFormatter(numfmt.Locale{}, datefmt.Style{}, nil, DefaultCurrencySymbol)
	if err == nil {
		t.Fatal("invalid locale accepted")
	}

	if got, ok := fm.Text(Format{Kind: FormatNumber}, results.TypeInt64, int64(1234)); !ok || got != "1,234.00" {
		t.Fatalf("fallback formatter: %q, %v", got, ok)
	}
}

// TestFormatterCurrencySymbol checks that the symbol reaches the cells and
// the menu title, and that a refused symbol falls back to the default.
func TestFormatterCurrencySymbol(t *testing.T) {
	t.Parallel()

	cur := Format{Kind: FormatCurrency}
	shortCur := Format{Kind: FormatShortCurrency}

	for _, c := range []struct {
		symbol, text, title, shortText, shortTitle string
		refused                                    bool
	}{
		{DefaultCurrencySymbol, "$1,234.50", "Currency ($)", "$1.2k", "Short Currency ($)", false},
		{"R$", "R$1,234.50", "Currency (R$)", "R$1.2k", "Short Currency (R$)", false},
		{"€", "€1,234.50", "Currency (€)", "€1.2k", "Short Currency (€)", false},
		{"EUR", "EUR 1,234.50", "Currency (EUR)", "EUR 1.2k", "Short Currency (EUR)", false},
		{"", "$1,234.50", "Currency ($)", "$1.2k", "Short Currency ($)", true},
		{"R $", "$1,234.50", "Currency ($)", "$1.2k", "Short Currency ($)", true},
		{"$$$$$$$$$$$$$$$$$", "$1,234.50", "Currency ($)", "$1.2k", "Short Currency ($)", true}, // 17 bytes, over numfmt.MaxSymbolBytes
	} {
		fm, err := NewFormatter(numfmt.EnUS, datefmt.Style{}, time.UTC, c.symbol)
		if (err != nil) != c.refused {
			t.Errorf("%q: error %v, refused %v", c.symbol, err, c.refused)
		}

		if got, ok := fm.Text(cur, results.TypeFloat64, 1234.5); !ok || got != c.text {
			t.Errorf("%q: Text = %q, %v; want %q", c.symbol, got, ok, c.text)
		}

		if got := fm.Title(FormatCurrency); got != c.title {
			t.Errorf("%q: Title = %q, want %q", c.symbol, got, c.title)
		}

		if got, ok := fm.Text(shortCur, results.TypeFloat64, 1234.5); !ok || got != c.shortText {
			t.Errorf("%q: Short Text = %q, %v; want %q", c.symbol, got, ok, c.shortText)
		}

		if got := fm.Title(FormatShortCurrency); got != c.shortTitle {
			t.Errorf("%q: Short Title = %q, want %q", c.symbol, got, c.shortTitle)
		}

		if spec, ok := fm.NumberSpec(FormatShortCurrency); !ok || !spec.Short() || spec.Symbol() != fm.Symbol() {
			t.Errorf("%q: NumberSpec(FormatShortCurrency) = %+v, %v", c.symbol, spec, ok)
		}

		if got := fm.Title(FormatNumber); got != Title(FormatNumber) {
			t.Errorf("%q: Number title = %q", c.symbol, got)
		}
	}

	// The zero Formatter, which panes hold before their first
	// SetFormatting, writes the default symbol.
	var zero Formatter
	if got, ok := zero.Text(cur, results.TypeInt64, int64(5)); !ok || got != "$5.00" {
		t.Errorf("zero Formatter: %q, %v", got, ok)
	}

	if got, ok := zero.Text(shortCur, results.TypeInt64, int64(1500)); !ok || got != "$1.5k" {
		t.Errorf("zero Formatter short: %q, %v", got, ok)
	}

	if _, ok := zero.Text(Format{Zone: ZoneLocal}, results.TypeTimestamp, time.Unix(0, 0)); !ok {
		t.Error("zero Formatter: no local zone")
	}

	// It has no America/Sao_Paulo: such a column shows the raw UTC text.
	if got, ok := zero.Text(Format{Zone: ZoneSaoPaulo}, results.TypeTimestamp, time.Unix(0, 0)); ok {
		t.Errorf("zero Formatter: São Paulo gave %q", got)
	}

	if got, ok := zero.Text(Format{Kind: FormatMacDate}, results.TypeTimestamp, time.Unix(0, 0)); !ok || got != "Jan 1, 1970" {
		t.Errorf("zero Formatter: Mac Style (Date) gave %q, %v; want the en-US style", got, ok)
	}
}

func BenchmarkFormatterText(b *testing.B) {
	enUS, ptBR := formatters(b)
	ts := time.Date(2024, 1, 2, 0, 4, 5, 123000, time.UTC)
	cases := []struct {
		name string
		f    Format
		typ  string
		v    any
	}{
		{"bytes", Format{Kind: FormatBytes}, results.TypeInt64, int64(1572864)},
		{"currency", Format{Kind: FormatCurrency}, results.TypeNumeric, "-1234567.891"},
		{"shortcurrency", Format{Kind: FormatShortCurrency}, results.TypeNumeric, "-1234567.891"},
		{"quantity", Format{Kind: FormatQuantity}, results.TypeFloat64, 1234.56},
		{"percent", Format{Kind: FormatPercent}, results.TypeFloat64, 0.125},
		{"si", Format{Kind: FormatSI}, results.TypeInt64, int64(1234567)},
		{"number", Format{Kind: FormatNumber}, results.TypeFloat64, 1234.5678},
		{"ratio", Format{Kind: FormatRatio}, results.TypeFloat64, 0.123456},
		{"yesno", Format{Kind: FormatYesNo}, results.TypeBool, true},
		{"duration", Format{Kind: FormatDuration}, results.TypeInt64, int64(3723000)},
		{"local", Format{Zone: ZoneLocal}, results.TypeTimestamp, ts},
		{"seconds", Format{Kind: FormatSeconds, Zone: ZoneSaoPaulo}, results.TypeTimestamp, ts},
		{"macstyle", Format{Kind: FormatMacStyle}, results.TypeTimestamp, ts},
		{"brextended", Format{Kind: FormatBRExtended}, results.TypeDatetime, "2024-03-05T14:07:09.250000"},
		{"brdate", Format{Kind: FormatBRDate}, results.TypeDatetime, "2024-03-05T14:07:09"},
		{"relative", Format{Kind: FormatRelative}, results.TypeTimestamp, ts},
	}

	for _, c := range cases {
		for _, side := range []struct {
			name string
			fm   Formatter
		}{{"en_US", enUS}, {"pt_BR", ptBR}} {
			b.Run(c.name+"/"+side.name, func(b *testing.B) {
				b.ReportAllocs()

				for b.Loop() {
					if _, ok := side.fm.Text(c.f, c.typ, c.v); !ok {
						b.Fatal("not formatted")
					}
				}
			})
		}
	}
}

// BenchmarkFormatCell is the control: the raw text the grid shows today.
func BenchmarkFormatCell(b *testing.B) {
	cases := []struct {
		name, typ string
		v         any
	}{
		{"int64", results.TypeInt64, int64(1572864)},
		{"numeric", results.TypeNumeric, "-1234567.891"},
		{"float64", results.TypeFloat64, 1234.5678},
		{"timestamp", results.TypeTimestamp, time.Date(2024, 1, 2, 0, 4, 5, 123000, time.UTC)},
		{"datetime", results.TypeDatetime, "2024-03-05T14:07:09.250000"},
	}

	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_ = results.FormatCell(c.typ, c.v)
			}
		})
	}
}
