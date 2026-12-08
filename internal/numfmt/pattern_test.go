package numfmt

import (
	"errors"
	"strings"
	"testing"
)

const (
	nbsp   = " "
	nnbsp  = " "
	rsquo  = "’"
	amount = "-1234567.5"
)

// TestParseLocaleCLDR lays out currency with the standard currency
// patterns of CLDR (the negative one where CLDR gives it).
func TestParseLocaleCLDR(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, dec, group, pos, neg string
		wantPos, wantNeg           string
	}{
		{"en_US", ".", ",", "¤#,##0.00", "", "R$1,234,567.50", "-R$1,234,567.50"},
		{"en_US accounting", ".", ",", "¤#,##0.00", "(¤#,##0.00)", "R$1,234,567.50", "(R$1,234,567.50)"},
		{"pt_BR", ",", ".", "¤" + nbsp + "#,##0.00", "-¤" + nbsp + "#,##0.00", "R$" + nbsp + "1.234.567,50", "-R$" + nbsp + "1.234.567,50"},
		{"de_DE", ",", ".", "#,##0.00" + nbsp + "¤", "", "1.234.567,50" + nbsp + "R$", "-1.234.567,50" + nbsp + "R$"},
		{"fr_FR", ",", nnbsp, "#,##0.00" + nbsp + "¤", "", "1" + nnbsp + "234" + nnbsp + "567,50" + nbsp + "R$", "-1" + nnbsp + "234" + nnbsp + "567,50" + nbsp + "R$"},
		{"de_CH", ".", rsquo, "¤" + nbsp + "#,##0.00", "¤-#,##0.00", "R$" + nbsp + "1" + rsquo + "234" + rsquo + "567.50", "R$-1" + rsquo + "234" + rsquo + "567.50"},
		{"nl_NL", ",", ".", "¤" + nbsp + "#,##0.00", "¤" + nbsp + "-#,##0.00", "R$" + nbsp + "1.234.567,50", "R$" + nbsp + "-1.234.567,50"},
		{"hi_IN", ".", ",", "¤#,##,##0.00", "", "R$12,34,567.50", "-R$12,34,567.50"},
		{"ja_JP", ".", ",", "¤#,##0", "-¤#,##0", "R$1,234,567.50", "-R$1,234,567.50"},
		// NSNumberFormatter reports the positive pattern as the negative one.
		{"AppKit pt_BR", ",", ".", "¤" + nbsp + "#,##0.00", "¤" + nbsp + "#,##0.00", "R$" + nbsp + "1.234.567,50", "-R$" + nbsp + "1.234.567,50"},
		{"AppKit de_DE", ",", ".", "#,##0.00" + nbsp + "¤", "#,##0.00" + nbsp + "¤", "1.234.567,50" + nbsp + "R$", "-1.234.567,50" + nbsp + "R$"},
		{"quoted", ".", ",", "'BRL' ¤¤#,##0.00", "", "BRL R$1,234,567.50", "-BRL R$1,234,567.50"},
	}

	spec := Currency("R$")
	n := mustDecimal(t, amount)
	p := mustDecimal(t, amount[1:])

	for _, c := range cases {
		loc, err := ParseLocale(c.dec, c.group, c.pos, c.neg)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)

			continue
		}

		if got := mustFormatIn(t, spec, loc, p); got != c.wantPos {
			t.Errorf("%s positive: got %q, want %q", c.name, got, c.wantPos)
		}

		if got := mustFormatIn(t, spec, loc, n); got != c.wantNeg {
			t.Errorf("%s negative: got %q, want %q", c.name, got, c.wantNeg)
		}
	}
}

func TestCurrencyLayoutOptions(t *testing.T) {
	t.Parallel()

	deDE, err := ParseLocale(",", ".", "#,##0.00 ¤", "")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		spec Spec
		loc  Locale
		in   Value
		want string
	}{
		{Currency("EUR"), deDE, Float(-2.5), "-2,50 EUR"},
		{Currency("USD"), deDE, Float(2.5), "2,50 USD"},
		{Currency("$").WithNegative(Parens), deDE, Float(-2.5), "(2,50 $)"},
		{Currency("$"), deDE, Float(-0.001), "0,00 $"},
		{Currency("USD"), EnUS, Float(-2.5), "-USD 2.50"},
		{Currency("USD"), Locale{Decimal: ".", Group: ",", Primary: 3, Currency: Affixes{Suffix: "¤"}}, Float(2.5), "2.50 USD"},
		{Currency("EUR").WithShort(true), deDE, Float(-1500000), "-1,5M EUR"},
		{Currency("$").WithShort(true).WithNegative(Parens), deDE, Float(-1250), "(1,3k $)"},
		{Currency("$").WithShort(true), deDE, Float(-0.4), "0 $"},
	}

	for _, c := range cases {
		if got := mustFormatIn(t, c.spec, c.loc, c.in); got != c.want {
			t.Errorf("%v %+v: got %q, want %q", c.spec, c.in, got, c.want)
		}
	}
}

func TestParseLocaleErrors(t *testing.T) {
	t.Parallel()

	p64 := "¤" + strings.Repeat("#", MaxPatternBytes-len("¤")-len("0")) + "0"
	p65 := "¤" + strings.Repeat("#", MaxPatternBytes-len("¤")) + "0"

	if len(p64) != MaxPatternBytes || len(p65) != MaxPatternBytes+1 {
		t.Fatalf("pattern sizes %d, %d", len(p64), len(p65))
	}

	if _, err := ParseLocale(".", ",", p64, ""); err != nil {
		t.Errorf("64-byte pattern: %v", err)
	}

	bad := []struct{ dec, group, pos, neg string }{
		{".", ",", p65, ""},
		{".", ",", "¤#,##0.00", p65},
		{".", ",", "#,##0.00", ""},        // no symbol
		{".", ",", "¤#,##0.00 ¤", ""},     // two symbols
		{".", ",", "¤", ""},               // no number
		{".", ",", "¤#,##0.00;-¤#", ""},   // sub-patterns
		{".", ",", "'¤#,##0.00", ""},      // open quote
		{".", ",", "¤#,##########0", ""},  // grouping 10
		{".", ",", "¤#,##0,", ""},         // grouping 0
		{".", ".", "¤#,##0.00", ""},       // same separators
		{"", ",", "¤#,##0.00", ""},        // no decimal separator
		{".", ",", "\xff¤#,##0.00", ""},   // not UTF-8
		{".", ",", "¤#,##0.00", "-#,##0"}, // negative without symbol
	}

	for _, c := range bad {
		if _, err := ParseLocale(c.dec, c.group, c.pos, c.neg); !errors.Is(err, ErrSpec) {
			t.Errorf("%+v: got %v, want ErrSpec", c, err)
		}
	}
}

// TestLocaleNegativeNeedsSign: a negative currency layout without "-" or
// "(" is invalid; the zero layout (en-US) and a parenthesized one are
// valid.
func TestLocaleNegativeNeedsSign(t *testing.T) {
	t.Parallel()

	base := Locale{Decimal: ".", Group: ",", Primary: 3}

	for _, c := range []struct {
		neg Affixes
		ok  bool
	}{
		{Affixes{}, true},
		{Affixes{Prefix: "-¤"}, true},
		{Affixes{Prefix: "(¤", Suffix: ")"}, true},
		{Affixes{Suffix: " ¤-"}, true},
		{Affixes{Prefix: "¤"}, false},
		{Affixes{Prefix: "¤ "}, false},
	} {
		l := base
		l.CurrencyNeg = c.neg

		if err := l.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: %v, want valid %v", c.neg, err, c.ok)
		}
	}
}

func FuzzParseLocale(f *testing.F) {
	f.Add(".", ",", "¤#,##0.00", "")
	f.Add(",", ".", "¤"+nbsp+"#,##0.00", "-¤"+nbsp+"#,##0.00")
	f.Add(",", nnbsp, "#,##0.00"+nbsp+"¤", "(#,##0.00 ¤)")
	f.Add(".", ",", "¤#,##,##0.00", "'x'¤-#")

	f.Fuzz(func(t *testing.T, dec, group, pos, neg string) {
		loc, err := ParseLocale(dec, group, pos, neg)
		if err != nil {
			if !errors.Is(err, ErrSpec) {
				t.Fatalf("error %v does not wrap ErrSpec", err)
			}

			return
		}

		for _, v := range []Value{Int(0), Int(-1234567), Float(1e9), Float(-0.5)} {
			for _, s := range []Spec{Currency("R$"), Currency("USD").WithNegative(Parens), Number(), Bytes(IEC)} {
				out, err := s.FormatIn(loc, v)
				if err != nil && !errors.Is(err, ErrTooLong) {
					t.Fatalf("FormatIn(%+v, %v): %v", loc, s, err)
				}

				if len(out) > MaxOutputBytes {
					t.Fatalf("FormatIn = %d bytes", len(out))
				}
			}
		}
	})
}
