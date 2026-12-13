package colstyle

import (
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// TestFormatterDecimalFraction: the formatter that wrote a cell aligns it
// whatever its currency symbol or grouping separator; unit suffixes and
// another currency's symbol still do not align (controls).
func TestFormatterDecimalFraction(t *testing.T) {
	cur := Format{Kind: FormatCurrency}

	for _, sym := range []string{"kr", "zł", "Kč", "RM", "Ft", "Fr.", "円", "元", "lei", "USDT", "$", "€"} {
		fm, err := NewFormatter(numfmt.EnUS, datefmt.Style{}, time.UTC, sym)
		if err != nil {
			t.Fatal(err)
		}

		sep, _ := fm.DecimalSeparator(cur, results.TypeFloat64)

		for _, v := range []float64{1234.5, -1234.5, 0.25} {
			text, _ := fm.Text(cur, results.TypeFloat64, v)
			if frac, hasSep, ok := fm.DecimalFraction(text, sep); !ok || !hasSep || frac != 2 {
				t.Errorf("symbol %q: DecimalFraction(%q) = %d, %v, %v; want 2, true, true", sym, text, frac, hasSep, ok)
			}
		}
	}

	for _, grp := range []string{"٬", "·", ", ", " ", "."} {
		dec := "."
		if grp == "." {
			dec = ","
		}

		fm, err := NewFormatter(numfmt.Locale{Decimal: dec, Group: grp, Primary: 3, Secondary: 3}, datefmt.Style{}, time.UTC, "$")
		if err != nil {
			t.Fatal(err)
		}

		num := Format{Kind: FormatNumber}
		sep, _ := fm.DecimalSeparator(num, results.TypeFloat64)
		text, _ := fm.Text(num, results.TypeFloat64, 1234567.5)

		if frac, _, ok := fm.DecimalFraction(text, sep); !ok || frac < 1 {
			t.Errorf("group %q: DecimalFraction(%q) = %d, %v", grp, text, frac, ok)
		}
	}

	fm, err := NewFormatter(numfmt.EnUS, datefmt.Style{}, time.UTC, "kr")
	if err != nil {
		t.Fatal(err)
	}

	for _, text := range []string{"512 B", "1.5 MiB", "1.5k", "1.5e-07", "NaN", "1.50 zł", "1-2.5"} {
		if _, _, ok := fm.DecimalFraction(text, "."); ok {
			t.Errorf("control: DecimalFraction(%q) aligns", text)
		}
	}

	// The formatter-free function keeps its rules (control).
	if _, _, ok := DecimalFraction("1,234.50 kr", "."); ok {
		t.Error("control: package DecimalFraction took kr")
	}

	if frac, _, ok := DecimalFraction("$1,234.50", "."); !ok || frac != 2 {
		t.Error("control: package DecimalFraction refused $1,234.50")
	}
}

// BenchmarkFormatterDecimalFraction: the scan with a formatter's symbol
// and group, as the grid uses it once it calls Formatter.DecimalFraction.
func BenchmarkFormatterDecimalFraction(b *testing.B) {
	fm, err := NewFormatter(numfmt.EnUS, datefmt.Style{}, time.UTC, "kr")
	if err != nil {
		b.Fatal(err)
	}

	texts := slices.Concat(decimalBenchTexts, []struct{ name, text string }{{"symbol", "1,234.50 kr"}})

	for _, c := range texts {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, _, _ = fm.DecimalFraction(c.text, ".")
			}
		})
	}
}

// TestDecimalFractionMinusSign: the minus sign U+2212, which CLDR
// negative patterns (and so numfmt) write, aligns like "-"; two signs
// still do not (control).
func TestDecimalFractionMinusSign(t *testing.T) {
	loc, err := numfmt.ParseLocale(",", " ", "#,##0.00 ¤", "−#,##0.00 ¤")
	if err != nil {
		t.Fatal(err)
	}

	fm, err := NewFormatter(loc, datefmt.Style{}, time.UTC, "kr")
	if err != nil {
		t.Fatal(err)
	}

	cur := Format{Kind: FormatCurrency}
	sep, _ := fm.DecimalSeparator(cur, results.TypeFloat64)
	text, _ := fm.Text(cur, results.TypeFloat64, -1234.5)

	if frac, _, ok := fm.DecimalFraction(text, sep); !ok || frac != 2 {
		t.Errorf("DecimalFraction(%q) = %d, %v; want 2, true", text, frac, ok)
	}

	if frac, _, ok := DecimalFraction("−1,234.50", "."); !ok || frac != 2 {
		t.Errorf("package DecimalFraction(−1,234.50) = %d, %v", frac, ok)
	}

	if _, _, ok := DecimalFraction("−-1,234.50", "."); ok {
		t.Error("control: two signs align")
	}
}
