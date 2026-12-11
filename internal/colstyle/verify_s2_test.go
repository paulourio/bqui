package colstyle

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

func TestRepro_S2_6_DecimalFractionRejectsCurrencyFormats(t *testing.T) {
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
