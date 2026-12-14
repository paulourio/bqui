package colstyle

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

func TestAlignDecimalEncodeDecode(t *testing.T) {
	t.Parallel()

	var s Styles
	s = mustWith(t, s, "amount", Style{Align: AlignDecimal})
	s = mustWith(t, s, "rate", Style{Format: Format{Kind: FormatPercent}, Align: AlignDecimal})

	b, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}

	got, notes, err := Decode(b)
	if err != nil || len(notes) != 0 {
		t.Fatalf("Decode: %v %v", err, notes)
	}

	if !reflect.DeepEqual(got, s) {
		t.Fatalf("round trip: %+v, want %+v", got, s)
	}

	if AlignTitle(AlignDecimal) != "Decimal" {
		t.Errorf("AlignTitle(AlignDecimal) = %q, want Decimal", AlignTitle(AlignDecimal))
	}
}

func TestAlignEnabled(t *testing.T) {
	t.Parallel()

	for _, typ := range []string{results.TypeInt64, results.TypeFloat64, results.TypeNumeric, results.TypeBigNumeric} {
		if !AlignEnabled(AlignDecimal, typ) {
			t.Errorf("AlignEnabled(AlignDecimal, %s) = false, want true", typ)
		}
	}

	for _, typ := range []string{results.TypeString, results.TypeBool, results.TypeDate, results.TypeTimestamp, results.TypeBytes, results.TypeJSON} {
		if AlignEnabled(AlignDecimal, typ) {
			t.Errorf("AlignEnabled(AlignDecimal, %s) = true, want false", typ)
		}

		for _, a := range []Align{AlignAuto, AlignLeft, AlignCenter, AlignRight} {
			if !AlignEnabled(a, typ) {
				t.Errorf("AlignEnabled(%q, %s) = false, want true", a, typ)
			}
		}
	}
}

func TestDecimalAlignSeparator(t *testing.T) {
	t.Parallel()

	enUS, ptBR := formatters(t)

	cases := []struct {
		fm      Formatter
		f       Format
		typ     string
		wantSep string
		wantOK  bool
	}{
		{enUS, Format{}, results.TypeFloat64, ".", true},
		{ptBR, Format{}, results.TypeFloat64, ".", true}, // Default stays raw '.' even on pt-BR Mac
		{ptBR, Format{Kind: FormatRatio}, results.TypeFloat64, ",", true},
		{ptBR, Format{Kind: FormatPercent}, results.TypeFloat64, ",", true},
		{ptBR, Format{Kind: FormatNumber}, results.TypeNumeric, ",", true},
		{enUS, Format{Kind: FormatBytes}, results.TypeInt64, "", false},
		{enUS, Format{Kind: FormatSI}, results.TypeFloat64, "", false},
		{enUS, Format{Kind: FormatDuration}, results.TypeInt64, "", false},
		{enUS, Format{Kind: FormatYesNo}, results.TypeInt64, "", false},
		{enUS, Format{}, results.TypeString, "", false},
		// Saved date format on a column whose type changed to FLOAT64 degrades to Default.
		{ptBR, Format{Kind: FormatDate}, results.TypeFloat64, ".", true},
	}

	for _, c := range cases {
		sep, ok := c.fm.DecimalSeparator(c.f, c.typ)
		if sep != c.wantSep || ok != c.wantOK {
			t.Errorf("DecimalSeparator(%+v, %s) = (%q, %v), want (%q, %v)", c.f, c.typ, sep, ok, c.wantSep, c.wantOK)
		}
	}
}

func TestFormatterCellTextDecimalAlign(t *testing.T) {
	t.Parallel()

	enUS, ptBR := formatters(t)

	cases := []struct {
		fm     Formatter
		st     Style
		typ    string
		v      any
		want   string
		wantOK bool
	}{
		// Default + AlignDecimal: round to at most 6 fractional digits, half away from zero, trimmed.
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, 12345.6, "12345.6", true},
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, 123.45, "123.45", true},
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, 0.1234565, "0.123457", true},
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, -0.1234565, "-0.123457", true},
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, 0.1500001, "0.15", true},
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, 9.9999995, "10", true},
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, 1.5e-7, "1.5e-07", true},
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, math.NaN(), "", false},
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, math.Inf(1), "", false},
		{enUS, Style{Align: AlignDecimal}, results.TypeFloat64, nil, "", false},
		{enUS, Style{Align: AlignDecimal}, results.TypeInt64, int64(42), "42", true},
		{enUS, Style{Align: AlignDecimal}, results.TypeNumeric, "0.1234565", "0.123457", true},
		{enUS, Style{Align: AlignDecimal}, results.TypeBigNumeric, "12345678901234567890.1234565", "12345678901234567890.123457", true},
		// Default stays '.' on pt-BR; Ratio uses pt-BR ','.
		{ptBR, Style{Align: AlignDecimal}, results.TypeFloat64, 0.1234565, "0.123457", true},
		{ptBR, Style{Format: Format{Kind: FormatRatio}, Align: AlignDecimal}, results.TypeFloat64, 0.1234565, "0,123457", true},
		{ptBR, Style{Format: Format{Kind: FormatRatio}, Align: AlignDecimal}, results.TypeFloat64, 0.15, "0,15", true},
		// Other formats keep their own formatting untouched.
		{enUS, Style{Format: Format{Kind: FormatPercent}, Align: AlignDecimal}, results.TypeFloat64, 0.125, "12.5%", true},
		{enUS, Style{Format: Format{Kind: FormatNumber}, Align: AlignDecimal}, results.TypeFloat64, 1234.5678, "1,234.57", true},
		// Non-AlignDecimal Default still returns ok=false (raw FormatCell).
		{enUS, Style{Align: AlignRight}, results.TypeFloat64, 0.1234565, "", false},
		// AlignDecimal on a STRING column is ignored.
		{enUS, Style{Align: AlignDecimal}, results.TypeString, "12.34", "", false},
	}

	for _, c := range cases {
		got, ok := c.fm.CellText(c.st, c.typ, c.v)
		if got != c.want || ok != c.wantOK {
			t.Errorf("CellText(%+v, %s, %v) = (%q, %v), want (%q, %v)", c.st, c.typ, c.v, got, ok, c.want, c.wantOK)
		}
	}

	// Zero Formatter uses en-US and still handles DecimalSeparator.
	var zero Formatter
	if sep, ok := zero.DecimalSeparator(Format{Kind: FormatNumber}, results.TypeFloat64); sep != "." || !ok {
		t.Errorf("zero Formatter.DecimalSeparator = (%q, %v), want (\".\", true)", sep, ok)
	}

	if sep, ok := DecimalAlignSeparator(Format{Kind: FormatNumber}, results.TypeFloat64, numfmt.Locale{}); sep != "." || !ok {
		t.Errorf("empty Locale DecimalAlignSeparator = (%q, %v), want (\".\", true)", sep, ok)
	}
}

func TestDecimalFractionAndPad(t *testing.T) {
	t.Parallel()

	fracCases := []struct {
		text, sep string
		frac      int
		hasSep    bool
		ok        bool
	}{
		{"12345.6", ".", 1, true, true},
		{"123.45", ".", 2, true, true},
		{"0.125", ".", 3, true, true},
		{"42", ".", 0, false, true},
		{"-42", ".", 0, false, true},
		{"1,234", ".", 0, false, true},
		{"1,234.50", ".", 2, true, true},
		{"1.234,5", ",", 1, true, true},
		{"1.234", ",", 0, false, true},
		{"12.5%", ".", 1, true, true},
		{"12,34%", ",", 2, true, true},
		{"50%", ".", 0, false, true},
		{"1\u202f234,5", ",", 1, true, true},
		{"1\u202f234", ",", 0, false, true},
		// Non-alignable values fall back to right alignment.
		{"", ".", 0, false, false},
		{"1.5e-07", ".", 0, false, false},
		{"1e+21", ".", 0, false, false},
		{"NaN", ".", 0, false, false},
		{"Infinity", ".", 0, false, false},
		{"-Infinity", ".", 0, false, false},
		{"null", ".", 0, false, false},
		{"512 B", ".", 0, false, false},
		{"1.5 MiB", ".", 0, false, false},
		{"1.5k", ".", 0, false, false},
		{"Yes", ".", 0, false, false},
		{"12.", ".", 0, false, false},
		{".5", ".", 0, false, false},
	}

	for _, c := range fracCases {
		frac, hasSep, ok := DecimalFraction(c.text, c.sep)
		if frac != c.frac || hasSep != c.hasSep || ok != c.ok {
			t.Errorf("DecimalFraction(%q, %q) = (%d, %v, %v), want (%d, %v, %v)",
				c.text, c.sep, frac, hasSep, ok, c.frac, c.hasSep, c.ok)
		}
	}

	padCases := []struct {
		text, sep string
		maxFrac   int
		digits    int
		needSep   bool
	}{
		{"0.125", ".", 3, 0, false},
		{"123.45", ".", 3, 1, false},
		{"12345.6", ".", 3, 2, false},
		{"42", ".", 3, 3, true},
		{"12.5%", ".", 2, 1, false},
		{"50%", ".", 2, 2, true},
		{"1.5e-07", ".", 3, 0, false},
		{"NaN", ".", 3, 0, false},
		{"0.1234", ".", 3, 0, false}, // exceeds maxFrac → flush right, never negative
		{"42", ".", 0, 0, false},     // integer-only column → no wasted separator space
	}

	for _, c := range padCases {
		d, sep := DecimalPad(c.text, c.sep, c.maxFrac)
		if d != c.digits || sep != c.needSep {
			t.Errorf("DecimalPad(%q, %q, %d) = (%d, %v), want (%d, %v)",
				c.text, c.sep, c.maxFrac, d, sep, c.digits, c.needSep)
		}
	}
}

func TestFormatPrecision(t *testing.T) {
	t.Parallel()

	enUS, ptBR := formatters(t)

	// Encode/decode round-trip (including explicit 0 decimals and Auto)
	// and out-of-range precision rejection.
	var s Styles
	s = mustWith(t, s, "a", Style{Format: Format{Precision: Decimals(3)}, Align: AlignDecimal})
	s = mustWith(t, s, "b", Style{Format: Format{Kind: FormatPercent, Precision: Decimals(4)}})
	s = mustWith(t, s, "c", Style{Format: Format{Kind: FormatCurrency, Precision: Decimals(0)}})
	s = mustWith(t, s, "d", Style{Format: Format{Kind: FormatNumber}})

	b, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}

	got, notes, err := Decode(b)
	if err != nil || len(notes) != 0 || !reflect.DeepEqual(got, s) {
		t.Fatalf("Precision round trip: %+v, notes %v, err %v", got, notes, err)
	}

	if dec, ok := got.Get("c").Format.Precision.Decimals(); !ok || dec != 0 {
		t.Fatalf("explicit 0 precision lost: %+v", got.Get("c").Format)
	}

	if !got.Get("d").Format.Precision.IsAuto() {
		t.Fatalf("Auto precision changed: %+v", got.Get("d").Format)
	}

	bad := []byte(`{"v":1,"columns":[` +
		`{"name":"x","format":{"kind":"number","precision":9},"align":"decimal"},` +
		`{"name":"y","format":{"kind":"number","precision":-1}}]}`)
	dec, notes, err := Decode(bad)
	if err != nil || len(notes) != 2 ||
		dec.Get("x").Format != (Format{Kind: FormatNumber}) || dec.Get("x").Align != AlignDecimal ||
		dec.Get("y").Format != (Format{Kind: FormatNumber}) {
		t.Fatalf("bad precision decode: %+v, notes %v, err %v", dec, notes, err)
	}

	if PrecisionTitle(PrecisionAuto) != "Auto" || PrecisionTitle(Decimals(0)) != "0" || PrecisionTitle(Decimals(1)) != "1" || PrecisionTitle(Decimals(6)) != "6" {
		t.Errorf("PrecisionTitle unexpected: %q %q %q %q",
			PrecisionTitle(PrecisionAuto), PrecisionTitle(Decimals(0)), PrecisionTitle(Decimals(1)), PrecisionTitle(Decimals(6)))
	}

	if !Shows(Format{Precision: Decimals(0)}, results.TypeFloat64) ||
		!Shows(Format{Precision: Decimals(2)}, results.TypeFloat64) ||
		Shows(Format{Precision: Decimals(2)}, results.TypeString) {
		t.Error("Shows(Precision) mismatch")
	}

	// PrecisionEnabled: enabled on every numeric format but Yes/No,
	// disabled on non-numeric types.
	for _, k := range []FormatKind{
		FormatDefault, FormatNumber, FormatQuantity, FormatCurrency, FormatPercent, FormatRatio,
		FormatBytes, FormatShortCurrency, FormatSI, FormatDuration,
	} {
		if !PrecisionEnabled(k, results.TypeFloat64) {
			t.Errorf("PrecisionEnabled(%q, FLOAT64) = false, want true", k)
		}
	}

	if PrecisionEnabled(FormatYesNo, results.TypeInt64) {
		t.Error("PrecisionEnabled(Yes/No, INT64) = true, want false")
	}

	if PrecisionEnabled(FormatDefault, results.TypeString) || PrecisionEnabled(FormatDefault, results.TypeTimestamp) {
		t.Error("PrecisionEnabled true on non-numeric column")
	}

	// Saved incompatible format (e.g. Date on a column now FLOAT64) falls back to Default and enables Precision.
	if !PrecisionEnabled(FormatDate, results.TypeFloat64) {
		t.Error("PrecisionEnabled(FormatDate, FLOAT64) = false, want true")
	}

	cases := []struct {
		fm   Formatter
		st   Style
		typ  string
		v    any
		want string
	}{
		// Default + Precision (standalone and with AlignDecimal): rounded, trimmed, 0.15 → 0.2.
		{enUS, Style{Format: Format{Precision: Decimals(0)}}, results.TypeFloat64, 123.5, "124"},
		{enUS, Style{Format: Format{Precision: Decimals(1)}}, results.TypeFloat64, 0.15, "0.2"},
		{enUS, Style{Format: Format{Precision: Decimals(1)}, Align: AlignDecimal}, results.TypeFloat64, 0.15, "0.2"},
		{enUS, Style{Format: Format{Precision: Decimals(3)}, Align: AlignDecimal}, results.TypeFloat64, 0.1234565, "0.123"},
		{enUS, Style{Format: Format{Precision: Decimals(3)}, Align: AlignDecimal}, results.TypeFloat64, 12345.6, "12345.6"},
		{enUS, Style{Format: Format{Precision: Decimals(3)}, Align: AlignDecimal}, results.TypeInt64, int64(42), "42"},
		// Ratio + Precision: fixed decimals with locale separator, no grouping.
		{ptBR, Style{Format: Format{Kind: FormatRatio, Precision: Decimals(0)}}, results.TypeFloat64, 0.6, "1"},
		{ptBR, Style{Format: Format{Kind: FormatRatio, Precision: Decimals(1)}}, results.TypeFloat64, 0.15, "0,2"},
		{ptBR, Style{Format: Format{Kind: FormatRatio, Precision: Decimals(3)}, Align: AlignDecimal}, results.TypeFloat64, 1.5, "1,500"},
		{enUS, Style{Format: Format{Kind: FormatRatio, Precision: Decimals(4)}}, results.TypeFloat64, 0.5, "0.5000"},
		// Percentage + Precision: trimmed, complements AlignDecimal.
		{enUS, Style{Format: Format{Kind: FormatPercent, Precision: Decimals(0)}}, results.TypeFloat64, 0.125, "13%"},
		{enUS, Style{Format: Format{Kind: FormatPercent, Precision: Decimals(3)}, Align: AlignDecimal}, results.TypeFloat64, 0.123455, "12.346%"},
		{enUS, Style{Format: Format{Kind: FormatPercent, Precision: Decimals(3)}, Align: AlignDecimal}, results.TypeFloat64, 0.125, "12.5%"},
		{enUS, Style{Format: Format{Kind: FormatPercent, Precision: Decimals(3)}, Align: AlignDecimal}, results.TypeFloat64, 0.5, "50%"},
		// Fixed-decimal formats override their fixed decimals with Precision.
		{enUS, Style{Format: Format{Kind: FormatNumber, Precision: Decimals(0)}}, results.TypeFloat64, 1234.5, "1,235"},
		{enUS, Style{Format: Format{Kind: FormatNumber, Precision: Decimals(4)}}, results.TypeFloat64, 1234.5, "1,234.5000"},
		{enUS, Style{Format: Format{Kind: FormatCurrency, Precision: Decimals(0)}}, results.TypeFloat64, 1234.5, "R$1,235"},
		{enUS, Style{Format: Format{Kind: FormatCurrency, Precision: Decimals(3)}}, results.TypeFloat64, 12.3456, "R$12.346"},
		{enUS, Style{Format: Format{Kind: FormatQuantity, Precision: Decimals(2)}}, results.TypeFloat64, 1234.5, "1,234.50"},
		// Unit and duration formats show exactly Precision decimals, as
		// on master; Precision 0 drops them.
		{enUS, Style{Format: Format{Kind: FormatBytes, Precision: Decimals(2)}}, results.TypeFloat64, 0.5, "0.50 B"},
		{enUS, Style{Format: Format{Kind: FormatBytes, Precision: Decimals(3)}}, results.TypeInt64, int64(1572864), "1.500 MiB"},
		{enUS, Style{Format: Format{Kind: FormatBytes, Precision: Decimals(0)}}, results.TypeInt64, int64(1572864), "2 MiB"},
		{enUS, Style{Format: Format{Kind: FormatSI, Precision: Decimals(4)}}, results.TypeInt64, int64(1500), "1.5000k"},
		{enUS, Style{Format: Format{Kind: FormatShortCurrency, Precision: Decimals(2)}}, results.TypeInt64, int64(1234567), "R$1.23M"},
		{enUS, Style{Format: Format{Kind: FormatDuration, Precision: Decimals(2)}}, results.TypeInt64, int64(1234567), "20m 34.57s"},
		// Controls: Auto keeps each format's own decimals.
		{enUS, Style{Format: Format{Kind: FormatBytes}}, results.TypeInt64, int64(1572864), "1.5 MiB"},
		{enUS, Style{Format: Format{Kind: FormatSI}}, results.TypeInt64, int64(1500), "1.5k"},
		{enUS, Style{Format: Format{Kind: FormatShortCurrency}}, results.TypeFloat64, 500.75, "R$501"},
		{enUS, Style{Format: Format{Kind: FormatDuration}}, results.TypeInt64, int64(3723000), "1h 02m 03s"},
		// Yes/No has no precision.
		{enUS, Style{Format: Format{Kind: FormatYesNo, Precision: Decimals(2)}}, results.TypeInt64, int64(1), "Yes"},
	}

	for _, c := range cases {
		got, ok := c.fm.CellText(c.st, c.typ, c.v)
		if !ok || got != c.want {
			t.Errorf("CellText(%+v, %s, %v) = (%q, %v), want (%q, true)", c.st, c.typ, c.v, got, ok, c.want)
		}
	}

	// FormatSpec applies Precision to every numeric format.
	if spec, ok := enUS.FormatSpec(Format{Kind: FormatCurrency, Precision: Decimals(0)}); !ok {
		t.Error("FormatSpec(Currency, 0) returned false")
	} else if d, fixed := spec.Decimals(); !fixed || d != 0 {
		t.Errorf("FormatSpec(Currency, 0) decimals = (%d, %v), want (0, true)", d, fixed)
	}

	if spec, ok := enUS.FormatSpec(Format{Kind: FormatSI, Precision: Decimals(4)}); !ok {
		t.Error("FormatSpec(SI, 4) returned false")
	} else if d, fixed := spec.Decimals(); !fixed || d != 4 {
		t.Errorf("FormatSpec(SI, 4) decimals = (%d, %v), want (4, true)", d, fixed)
	}

	if _, ok := enUS.FormatSpec(Format{}); ok {
		t.Error("FormatSpec(Default+Auto) = true, want false")
	}

	if spec, ok := enUS.FormatSpec(Format{Precision: Decimals(2)}); !ok {
		t.Error("FormatSpec(Default, 2) = false, want true")
	} else if m, capped := spec.MaxDecimals(); !capped || m != 2 {
		t.Errorf("FormatSpec(Default, 2) maxDecimals = (%d, %v), want (2, true)", m, capped)
	} else if got, _ := spec.Format(numfmt.Float(1234567.891)); got != "1,234,567.89" {
		// Charts keep grouping a Default column, as with Auto.
		t.Errorf("FormatSpec(Default, 2) formats 1234567.891 as %q, want 1,234,567.89", got)
	}

	// Control: the grid's Default text with a precision stays ungrouped.
	if got, ok := enUS.Text(Format{Precision: Decimals(2)}, results.TypeFloat64, 1234567.891); !ok || got != "1234567.89" {
		t.Errorf("Default + Precision 2 cell = (%q, %v), want 1234567.89", got, ok)
	}
}

// TestFormatWithKind keeps a precision across a format switch only when
// both formats can use it, so one hidden under Yes/No (an older bqui saves
// {"kind":"yesno","precision":2}) does not show up in the next format.
func TestFormatWithKind(t *testing.T) {
	t.Parallel()

	enUS, _ := formatters(t)

	s, notes, err := Decode([]byte(`{"v":1,"columns":[{"name":"n","format":{"kind":"yesno","precision":2}}]}`))
	if err != nil || len(notes) != 0 {
		t.Fatalf("Decode: %v %v", err, notes)
	}

	// Decode keeps the precision: on FLOAT64, Yes/No falls back to Default,
	// which shows it.
	yesNo := s.Get("n").Format
	if yesNo != (Format{Kind: FormatYesNo, Precision: Decimals(2)}) {
		t.Fatalf("decoded %+v", yesNo)
	}

	if got, ok := enUS.Text(yesNo, results.TypeFloat64, 0.123456); !ok || got != "0.12" {
		t.Errorf("Yes/No + Precision 2 on FLOAT64 = (%q, %v), want 0.12", got, ok)
	}

	for _, c := range []struct {
		name string
		from Format
		to   FormatKind
		typ  string
		want Format
	}{
		{"hidden under Yes/No", yesNo, FormatBytes, results.TypeInt64, Format{Kind: FormatBytes}},
		{"Yes/No falls back to Default", yesNo, FormatBytes, results.TypeFloat64, Format{Kind: FormatBytes, Precision: Decimals(2)}},
		{"control: both use it", Format{Kind: FormatNumber, Precision: Decimals(2)}, FormatBytes, results.TypeInt64, Format{Kind: FormatBytes, Precision: Decimals(2)}},
		{"new one cannot use it", Format{Kind: FormatNumber, Precision: Decimals(2)}, FormatYesNo, results.TypeInt64, Format{Kind: FormatYesNo}},
		{"zone kept", Format{Zone: ZoneLocal}, FormatBRDate, results.TypeTimestamp, Format{Kind: FormatBRDate, Zone: ZoneLocal}},
	} {
		if got := c.from.WithKind(c.to, c.typ); got != c.want {
			t.Errorf("%s: %+v to %s on %s = %+v, want %+v", c.name, c.from, c.to, c.typ, got, c.want)
		}
	}

	// The reported case: 1536 in Data Size shows its own decimals.
	auto, _ := enUS.Text(Format{Kind: FormatBytes}, results.TypeInt64, int64(1536))
	if got, ok := enUS.Text(yesNo.WithKind(FormatBytes, results.TypeInt64), results.TypeInt64, int64(1536)); !ok || got != auto {
		t.Errorf("Yes/No + Precision 2 switched to Data Size shows (%q, %v), want %q", got, ok, auto)
	}
}

// TestDecimalFractionCurrencyFormats: currency texts (letter symbols,
// suffix locales, ISO codes, parenthesized negatives) align on their
// decimal separator; dates, versions, addresses and unbalanced signs or
// parentheses do not.
func TestDecimalFractionCurrencyFormats(t *testing.T) {
	st := Style{Format: Format{Kind: FormatCurrency}, Align: AlignDecimal}

	// 1. Currency symbol with ASCII letter ("R$", "USD") in en-US
	fmBRL, err := NewFormatter(numfmt.EnUS, datefmt.EnUS, time.UTC, "R$")
	if err != nil {
		t.Fatal(err)
	}
	sep, sepOK := fmBRL.DecimalSeparator(st.Format, results.TypeFloat64)
	if !sepOK {
		t.Fatal("expected FormatCurrency to support DecimalSeparator")
	}
	cellBRL, _ := fmBRL.CellText(st, results.TypeFloat64, 1234.5)
	if frac, hasSep, ok := DecimalFraction(cellBRL, sep); !ok || !hasSep || frac != 2 {
		t.Errorf("DecimalFraction(%q, %q) = (%d, %v, %v), want (2, true, true)", cellBRL, sep, frac, hasSep, ok)
	}

	// 2. Suffix currency locale (e.g. de-DE: "1.234,50 €")
	deDE, err := numfmt.ParseLocale(",", ".", "#,##0.00 ¤", "-#,##0.00 ¤")
	if err != nil {
		t.Fatal(err)
	}
	fmDE, err := NewFormatter(deDE, datefmt.EnUS, time.UTC, "€")
	if err != nil {
		t.Fatal(err)
	}
	sepDE, _ := fmDE.DecimalSeparator(st.Format, results.TypeFloat64)
	cellDE, _ := fmDE.CellText(st, results.TypeFloat64, 1234.5)
	if frac, hasSep, ok := DecimalFraction(cellDE, sepDE); !ok || !hasSep || frac != 2 {
		t.Errorf("DecimalFraction(%q, %q) = (%d, %v, %v), want (2, true, true)", cellDE, sepDE, frac, hasSep, ok)
	}

	// 3. ISO codes and parenthesized negatives.
	for _, tc := range []struct {
		text, sep string
		frac      int
		hasSep    bool
		ok        bool
	}{
		{"USD 1,234.50", ".", 2, true, true},
		{"($1,234.50)", ".", 2, true, true},
		{"1.234,50 EUR", ",", 2, true, true},
		{"(1.234,50 €)", ",", 2, true, true},
		{"1.234 €", ",", 0, false, true},
		{"-1.234,50 €", ",", 2, true, true},
		{"1,234.50-", ".", 2, true, true},
		{"-1,234.50 USD", ".", 2, true, true},
		// Non-numeric text, dates, semvers, IPs, and unbalanced parens must be rejected.
		{"abc123.45", ".", 0, false, false},
		{"2026-01-01 12:34.56", ".", 0, false, false},
		{"v1.2.3", ".", 0, false, false},
		{"1.2.3.4", ".", 0, false, false},
		{"--123.45", ".", 0, false, false},
		{"-123.45-", ".", 0, false, false},
		{"($1,234.50", ".", 0, false, false},
		{"$1,234.50)", ".", 0, false, false},
	} {
		frac, hasSep, ok := DecimalFraction(tc.text, tc.sep)
		if frac != tc.frac || hasSep != tc.hasSep || ok != tc.ok {
			t.Errorf("DecimalFraction(%q, %q) = (%d, %v, %v), want (%d, %v, %v)",
				tc.text, tc.sep, frac, hasSep, ok, tc.frac, tc.hasSep, tc.ok)
		}
	}
}
