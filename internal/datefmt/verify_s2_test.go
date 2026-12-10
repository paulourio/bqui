package datefmt

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestRepro_S2_2_RelativeAndDaysBetweenDurationOverflow(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	future := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	past := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)

	if got := Relative(future, now); !strings.HasPrefix(got, "in ") || got == "just now" {
		t.Errorf("Relative(9999-12-31, 2026-12-10) = %q, want future 'in ~7978 years'", got)
	}
	if days := DaysBetween(now, future); days < 2_000_000 {
		t.Errorf("DaysBetween(2026-12-10, 9999-12-31) = %d (saturated at 292y), want 2912079", days)
	}
	if got := Relative(past, now); got == "292 years ago" {
		t.Errorf("Relative(0001-01-01, 2026-12-10) = %q (saturated at 292y), want ~2027 years ago", got)
	}
	if got := RelativeDays(math.MinInt); strings.Contains(got, "-") {
		t.Errorf("RelativeDays(math.MinInt) = %q, negative sign leaked via int negation overflow", got)
	}
}

func TestRepro_S2_8_BCYearsZeroAndNegativeInEraPatterns(t *testing.T) {
	bc1 := time.Date(0, 3, 15, 0, 0, 0, 0, time.UTC)    // 1 BC (ISO year 0)
	bc44 := time.Date(-43, 3, 15, 0, 0, 0, 0, time.UTC) // 44 BC (ISO year -43)

	if got := MustCompile("y G").Format(bc1, &English); got != "1 BC" {
		t.Errorf(`Format("y G", 1 BC) = %q, want "1 BC"`, got)
	}
	if got := MustCompile("yyyy G").Format(bc44, &English); got != "0044 BC" {
		t.Errorf(`Format("yyyy G", 44 BC) = %q, want "0044 BC"`, got)
	}
	if got := MustCompile("yy G").Format(bc44, &English); got != "44 BC" {
		t.Errorf(`Format("yy G", 44 BC) = %q, want "44 BC"`, got)
	}
	if got := MustCompile("uuuu").Format(bc44, &English); got != "-0043" {
		t.Errorf(`Format("uuuu", 44 BC) = %q, want "-0043"`, got)
	}
}
