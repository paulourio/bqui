package datefmt

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the zones below, whatever the host has
)

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()

	z, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}

	return z
}

func TestPatternFormat(t *testing.T) {
	t.Parallel()

	sp := mustLocation(t, "America/Sao_Paulo")
	ts := time.Date(2024, 3, 5, 14, 7, 9, 250_000_000, time.UTC)
	midnight := time.Date(2024, 3, 5, 0, 7, 9, 0, time.UTC)

	cases := []struct {
		pattern string
		t       time.Time
		names   *Names
		want    string
	}{
		{"yyyy-MM-dd HH:mm:ss", ts, &English, "2024-03-05 14:07:09"},
		{"MMM d, y 'at' h:mm:ss a", ts, &English, "Mar 5, 2024 at 2:07:09 PM"},
		{"h:mm a", midnight, &English, "12:07 AM"},
		{"k:mm K", midnight, &English, "24:07 0"},
		{"MMM, yyyy", ts, &English, "Mar, 2024"},
		{"MMMM MMMMM EEEE EEE EEEEE", ts, &English, "March M Tuesday Tue T"},
		{"d 'de' MMMM 'de' yyyy, HH:mm", ts, &Portuguese, "5 de março de 2024, 14:07"},
		{"MMM/yyyy", ts, &Portuguese, "mar/2024"},
		{"dd/MM/yy", ts, &Portuguese, "05/03/24"},
		{"EEEE, cccc", ts, &Portuguese, "terça-feira, terça-feira"},
		{"HH:mm:ss.SSS", ts, &English, "14:07:09.250"},
		{"HH:mm:ss.S", ts.Add(999 * time.Millisecond), &English, "14:07:10.2"},
		{"'o''clock' ''", ts, &English, "o'clock '"},
		{"HH:mm z", ts.In(sp), &English, "11:07 -03"},
		{"HH:mm Z|xxx|XXX", ts.In(sp), &English, "11:07 -0300|-03:00|-03:00"},
		{"HH:mm XXX", ts, &English, "14:07 Z"},
		{"G yyyy", time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), &English, "AD 0001"},
		{"yyyy", time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC), &English, "9999"},
		{"", ts, &English, ""},
	}

	for _, c := range cases {
		p, err := Compile(c.pattern)
		if err != nil {
			t.Fatalf("Compile(%q): %v", c.pattern, err)
		}

		if got := p.Format(c.t, c.names); got != c.want {
			t.Errorf("%q: got %q, want %q", c.pattern, got, c.want)
		}
	}
}

func TestCompileErrors(t *testing.T) {
	t.Parallel()

	for _, pattern := range []string{
		"yyyy-MM-dd 'unclosed",
		"Q yyyy",     // quarters are not written
		"e",          // numeric weekday
		"SSSSSSSSSS", // ten letters
		"\xff",       // not UTF-8
		strings.Repeat("y", MaxPatternBytes+1),
	} {
		if _, err := Compile(pattern); !errors.Is(err, ErrPattern) {
			t.Errorf("Compile(%q): err %v, want ErrPattern", pattern, err)
		}
	}

	// A control just under the length bound compiles.
	if _, err := Compile(strings.Repeat("'a'", MaxPatternBytes/3)); err != nil {
		t.Errorf("a %d-byte pattern: %v", MaxPatternBytes/3*3, err)
	}
}

func TestHasZone(t *testing.T) {
	t.Parallel()

	for pattern, want := range map[string]bool{
		"h:mm:ss a":     false,
		"h:mm:ss a z":   true,
		"HH:mm 'zz'":    false,
		"HH:mm:ss xxx":  true,
		"yyyy-MM-dd":    false,
		"d MMM y, OOOO": true,
	} {
		if got := MustCompile(pattern).HasZone(); got != want {
			t.Errorf("%q: HasZone %v, want %v", pattern, got, want)
		}
	}
}

func TestNewStyle(t *testing.T) {
	t.Parallel()

	st, err := NewStyle("d 'de' MMM 'de' y", "HH:mm:ss", "d 'de' MMM 'de' y HH:mm:ss", Portuguese)
	if err != nil {
		t.Fatal(err)
	}

	ts := time.Date(2024, 3, 5, 14, 7, 9, 0, time.UTC)
	if got := st.DateTime.Format(ts, &st.Names); got != "5 de mar de 2024 14:07:09" {
		t.Errorf("pt-BR medium: %q", got)
	}

	bad := English
	bad.Months[2] = ""

	if _, err := NewStyle("y", "H", "y H", bad); !errors.Is(err, ErrPattern) {
		t.Errorf("an empty month name: err %v", err)
	}

	long := English
	long.AM = strings.Repeat("a", MaxNameBytes+1)

	if _, err := NewStyle("y", "H", "y H", long); !errors.Is(err, ErrPattern) {
		t.Errorf("a long AM marker: err %v", err)
	}

	long.AM = strings.Repeat("a", MaxNameBytes) // control at the bound
	if _, err := NewStyle("y", "H", "y H", long); err != nil {
		t.Errorf("an AM marker of %d bytes: %v", MaxNameBytes, err)
	}

	if _, err := NewStyle("", "H", "y H", English); !errors.Is(err, ErrPattern) {
		t.Errorf("an empty date pattern: err %v", err)
	}

	if (Style{}).OrEnUS().Date.Format(ts, &English) != "Mar 5, 2024" {
		t.Error("the zero Style does not fall back to en-US")
	}
}

func TestRelative(t *testing.T) {
	t.Parallel()

	now := time.Date(2024, 3, 7, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		d    time.Duration // now - t
		want string
	}{
		{0, "just now"},
		{59 * time.Second, "just now"},
		{-59 * time.Second, "just now"},
		{time.Minute, "1 min ago"},
		{59*time.Minute + 59*time.Second, "59 min ago"},
		{time.Hour, "1 h ago"},
		{3*time.Hour + 59*time.Minute, "3 h ago"},
		{-2 * time.Hour, "in 2 h"},
		{day, "1 day ago"},
		{29 * day, "29 days ago"},
		{30 * day, "1 month ago"},
		{364 * day, "11 months ago"},
		{-45 * day, "in 1 month"},
		{365 * day, "1 year ago"},
		{3 * 365 * day, "3 years ago"},
	}

	for _, c := range cases {
		if got := Relative(now.Add(-c.d), now); got != c.want {
			t.Errorf("%v ago: got %q, want %q", c.d, got, c.want)
		}
	}
}

func TestRelativeDays(t *testing.T) {
	t.Parallel()

	for days, want := range map[int]string{
		0: "today", -1: "yesterday", 1: "tomorrow", -2: "2 days ago", 6: "in 6 days",
		-34: "1 month ago", 400: "in 1 year",
	} {
		if got := RelativeDays(days); got != want {
			t.Errorf("RelativeDays(%d) = %q, want %q", days, got, want)
		}
	}

	a := time.Date(2024, 2, 28, 23, 0, 0, 0, time.UTC)
	b := time.Date(2024, 3, 1, 1, 0, 0, 0, mustLocation(t, "America/Sao_Paulo"))

	if got := DaysBetween(a, b); got != 2 { // leap day between
		t.Errorf("DaysBetween = %d, want 2", got)
	}
}

func BenchmarkPatternFormat(b *testing.B) {
	p := MustCompile("MMM d, y 'at' h:mm:ss a")
	ts := time.Date(2024, 3, 5, 14, 7, 9, 0, time.UTC)
	buf := make([]byte, 0, 64)

	b.ReportAllocs()

	for b.Loop() {
		buf = p.Append(buf[:0], ts, &English)
	}
}

// TestRelativeFarDates: Relative and DaysBetween stay right for dates
// beyond time.Duration's 292 years, and RelativeDays(MinInt) has no sign
// leak.
func TestRelativeFarDates(t *testing.T) {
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

// TestEraPatternsBCYears: era patterns count BC years from 1 (ISO year 0
// is 1 BC), and "uuuu" keeps the ISO year with its sign.
func TestEraPatternsBCYears(t *testing.T) {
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
