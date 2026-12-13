package colstyle

import (
	"strings"
	"testing"
)

// decimalBenchTexts are typical, currency and adversarial (64
// characters) cell texts for the alignment scan.
var decimalBenchTexts = []struct{ name, text string }{
	{"typical", "1,234.50"},
	{"currency", "$1,234.50"},
	{"adversarial", strings.Repeat("1,2", 21) + ".5"},
}

// BenchmarkDecimalFraction: the alignment scan runs once per visible
// cell. It builds against the code before Formatter.DecimalFraction, for
// an A/B.
func BenchmarkDecimalFraction(b *testing.B) {
	for _, c := range decimalBenchTexts {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, _, _ = DecimalFraction(c.text, ".")
			}
		})
	}
}
