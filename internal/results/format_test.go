package results

import (
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
)

func TestFormatCivil(t *testing.T) {
	for _, tc := range []struct{ typ, text string }{
		{TypeDate, "0001-01-01"},
		{TypeDate, "9999-12-31"},
		{TypeDatetime, "2024-12-10T08:30:00"},
		{TypeDatetime, "2024-12-10T08:30:00.5"},
		{TypeTime, "00:00:00"},
		{TypeTime, "23:59:59.999999"},
	} {
		v, ok := ParseCivil(tc.typ, tc.text)
		if !ok {
			t.Fatalf("ParseCivil(%s, %q) failed", tc.typ, tc.text)
		}

		if got, ok := FormatCivil(tc.typ, v); !ok || got != tc.text {
			t.Errorf("FormatCivil(%s) = %q, %v; want %q", tc.typ, got, ok, tc.text)
		}
	}

	v, _ := ParseCivil(TypeDate, "2024-12-10")

	for _, typ := range []string{TypeTimestamp, "INT64"} {
		if got, ok := FormatCivil(typ, v); ok {
			t.Errorf("FormatCivil(%s) = %q, true; want false", typ, got)
		}
	}
}

// TestTimeFormatsSingleAlloc pins the per-cell time formatters at the one
// allocation of their result string.
func TestTimeFormatsSingleAlloc(t *testing.T) {
	frac := time.Date(2024, 1, 2, 3, 4, 5, 123456000, time.UTC)
	iv := arrow.MonthDayNanoInterval{Months: -14, Days: 3, Nanoseconds: -3723000001000}
	cases := []struct {
		name string
		fn   func() string
	}{
		{"FormatDatetime", func() string { return FormatDatetime(frac) }},
		{"FormatTimestamp", func() string { return FormatTimestamp(frac) }},
		{"FormatInterval", func() string { return FormatInterval(iv) }},
	}
	for _, c := range cases {
		if a := testing.AllocsPerRun(100, func() { _ = c.fn() }); a != 1 {
			t.Errorf("%s allocs = %.1f, want 1", c.name, a)
		}
	}
}

// BenchmarkFormatTimes covers the per-cell time formatters B7 touches,
// with and without a fraction.
func BenchmarkFormatTimes(b *testing.B) {
	whole := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	frac := time.Date(2024, 1, 2, 3, 4, 5, 123456000, time.UTC)
	cases := []struct {
		name string
		fn   func() string
	}{
		{"timestamp/whole", func() string { return FormatTimestamp(whole) }},
		{"timestamp/frac", func() string { return FormatTimestamp(frac) }},
		{"datetime/whole", func() string { return FormatDatetime(whole) }},
		{"datetime/frac", func() string { return FormatDatetime(frac) }},
		{"time/frac", func() string { return FormatTimeOfDay(frac) }},
		{"interval/ms", func() string {
			return FormatInterval(arrow.MonthDayNanoInterval{Months: -14, Days: 3, Nanoseconds: 3723500000000})
		}},
		{"interval/us", func() string {
			return FormatInterval(arrow.MonthDayNanoInterval{Months: 14, Days: -3, Nanoseconds: -3723000001000})
		}},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = c.fn()
			}
		})
	}
}
