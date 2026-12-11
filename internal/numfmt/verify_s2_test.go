package numfmt

import (
	"strings"
	"testing"
)

func TestRepro_S2_11_ForTicksCompactDurationDuplicatesAndSciTickLocale(t *testing.T) {
	// 1. Tiny Compact duration ticks share identical labels.
	tiny := Duration(Nanos, Compact).ForTicks(1e-40, 5e-39)
	a1, _ := tiny.Format(Float(1e-39))
	a2, _ := tiny.Format(Float(2e-39))
	if a1 == a2 {
		t.Errorf("Duration(Nanos, Compact).ForTicks(1e-40, 5e-39) produced identical labels %q for 1e-39 and 2e-39", a1)
	}

	// 2. Huge Compact duration ticks (>10^40 days) share identical labels.
	huge := Duration(Days, Compact).ForTicks(1e40, 1.4e41)
	b1, _ := huge.Format(Float(1.1e41))
	b2, _ := huge.Format(Float(1.2e41))
	if b1 == b2 {
		t.Errorf("Duration(Days, Compact).ForTicks(1e40, 1.4e41) produced identical labels %q for 1.1e41 and 1.2e41", b1)
	}

	// 3. sciTick ignores suffix currency locale layout (e.g. de-DE "#,##0.00 ¤").
	deDE, err := ParseLocale(",", ".", "#,##0.00 ¤", "-#,##0.00 ¤")
	if err != nil {
		t.Fatal(err)
	}
	curSci := Currency("€").ForTicks(1e23, 5e24)
	got, err := curSci.FormatIn(deDE, Float(1.5e24))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "€") {
		t.Errorf("Currency(€).ForTicks FormatIn(de-DE, 1.5e24) = %q, want trailing ' €' suffix matching locale", got)
	}
	gotNeg, err := curSci.FormatIn(deDE, Float(-1.5e24))
	if err != nil {
		t.Fatal(err)
	}
	if gotNeg != "-1,5e+24 €" {
		t.Errorf("Currency(€).ForTicks FormatIn(de-DE, -1.5e24) = %q, want %q", gotNeg, "-1,5e+24 €")
	}
}
