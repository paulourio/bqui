package search

import (
	"slices"
	"testing"
	"time"
)

var (
	testNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	day     = 24 * time.Hour
	grammar = NewGrammar("name")
)

func TestParseAgeAndWindows(t *testing.T) {
	ages := []struct {
		in   string
		want time.Duration
		ok   bool
	}{
		{"10m", 10 * time.Minute, true},
		{"10h", 10 * time.Hour, true},
		{"30d", 30 * day, true},
		{"2w", 14 * day, true},
		{"0h", 0, true},
		{"", 0, false},
		{"h", 0, false},
		{"10", 0, false},
		{"10y", 0, false},
		{"abc", 0, false},
		{"1.5h", 0, false},
		{"-3d", 0, false},
		{"+3d", 0, false},
		// The bound, 20 years (7,305 days): spans up to it work as typed (no cut at
		// 400 days); past it, and digits that overflow, are malformed.
		{"730d", 730 * day, true},
		{"7305d", MaxAge, true},
		{"1043w", 1043 * 7 * day, true},
		{"7306d", 0, false},
		{"1044w", 0, false},
		{"99999999m", 0, false},
		{"99999999999999999999d", 0, false},
	}
	for _, tc := range ages {
		got, ok := parseAge(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseAge(%q) = %v %v, want %v %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	windows := []struct {
		query string
		want  Window
		terms int
	}{
		{"past:10h", Window{Since: 10 * time.Hour}, 1},
		{"past:30d", Window{Since: 30 * day}, 1},
		{"between:30d-15d", Window{Since: 30 * day, Until: 15 * day}, 1},
		{"between:15d-30d", Window{Since: 30 * day, Until: 15 * day}, 1}, // reversed
		{"between:2w-0d", Window{Since: 14 * day}, 1},
		{"-past:1d", Window{Until: day}, 1},
		{"past:30d past:2d", Window{Since: 2 * day}, 2},
		{"past:30d between:60d-10d", Window{Since: 30 * day, Until: 10 * day}, 2},
		// Malformed or empty windows add no term while they are typed.
		{"past:abc", Window{}, 0},
		{"past:0h", Window{}, 0},
		{"past:", Window{}, 0},
		{"between:30d-", Window{}, 0},
		{"between:30d", Window{}, 0},
		{"between:0d-0d", Window{}, 0},
		// A point (equal ends) is a span no time fits: no term.
		{"between:15d-15d", Window{}, 0},
		{"between:2w-14d", Window{}, 0},
		// Past MaxAge: no term rather than a silent cut.
		{"past:730d", Window{Since: 730 * day}, 1},
		{"past:7306d", Window{}, 0},
		{"between:730d-500d", Window{Since: 730 * day, Until: 500 * day}, 1},
		{"-between:30d-15d", Window{}, 1}, // a hide window, not the positive one
	}
	for _, tc := range windows {
		q := Parse(tc.query, grammar)
		if got := q.Window(); got != tc.want || len(q.Terms()) != tc.terms {
			t.Errorf("%q window = %+v with %d terms, want %+v with %d", tc.query, got, len(q.Terms()), tc.want, tc.terms)
		}
	}

	if !(Window{Since: day, Until: 15 * day}).Empty() || (Window{Since: 30 * day, Until: 15 * day}).Empty() {
		t.Error("Empty misreads a window")
	}

	lo, hi := Window{Since: 30 * day, Until: 15 * day}.Bounds(testNow)
	if !lo.Equal(testNow.Add(-30*day)) || !hi.Equal(testNow.Add(-15*day)) {
		t.Errorf("Bounds = %v %v", lo, hi)
	}

	if lo, hi := (Window{}).Bounds(testNow); !lo.IsZero() || !hi.IsZero() {
		t.Errorf("zero window Bounds = %v %v", lo, hi)
	}
}

// timedRow is a row with a name and times.
type timedRow struct {
	name              string
	created, modified time.Time
}

func (r timedRow) Field(name string) (string, bool) { return r.name, name == "name" }

func (r timedRow) RowTimes() (created, modified time.Time) { return r.created, r.modified }

func TestWindowMatchesCreatedOrModified(t *testing.T) {
	ago := func(d time.Duration) time.Time { return testNow.Add(-d) }
	rows := []Row{
		timedRow{name: "new", created: ago(2 * day)},
		timedRow{name: "changed", created: ago(40 * day), modified: ago(20 * day)},
		timedRow{name: "old", created: ago(40 * day), modified: ago(35 * day)},
		timedRow{name: "saved", modified: ago(20 * day)}, // no created time
		timedRow{name: "timeless"},
		mapRow{"name": "untimed"}, // not Timed
	}
	tests := []struct {
		query string
		want  []string
	}{
		{"", []string{"new", "changed", "old", "saved", "timeless", "untimed"}},
		{"past:7d", []string{"new"}},
		{"past:30d", []string{"new", "changed", "saved"}},
		{"between:30d-15d", []string{"changed", "saved"}},
		{"between:30d-15d changed", []string{"changed"}},
		// -past: shows what past: hides, among rows with a time: rows
		// without times drop out as for any window.
		{"-past:7d", []string{"changed", "old", "saved"}},
		{"-past:30d", []string{"old"}},
		// -between: hides a row whose primary time (created, else
		// modified) is in it; rows without times stay.
		{"-between:30d-15d", []string{"new", "changed", "old", "timeless", "untimed"}},
		{"-between:45d-38d", []string{"new", "saved", "timeless", "untimed"}},
		{"past:1d between:30d-15d", nil},
	}
	for _, tc := range tests {
		q := Parse(tc.query, grammar).At(testNow)
		var got []string
		for _, r := range rows {
			if q.Match(r) {
				name, _ := r.Field("name")
				got = append(got, name)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q kept %v, want %v", tc.query, got, tc.want)
		}
	}

	// Without At, windows resolve at the current time.
	if !Parse("past:1h", grammar).Match(timedRow{name: "x", created: time.Now()}) {
		t.Error("an unresolved window misses a row created now")
	}
}

func TestKeepRecomputesWindows(t *testing.T) {
	q := Parse("orders past:1d -between:30d-15d l:env", grammar)
	kept := q.Keep(func(t Term) bool { return !isWindow(t.Field) })
	if !kept.Window().IsZero() || len(kept.hide) != 0 || len(kept.Terms()) != 2 {
		t.Errorf("Keep without windows = %+v", kept)
	}

	if w := q.Keep(func(Term) bool { return true }).Window(); w != q.Window() {
		t.Errorf("Keep all window = %+v, want %+v", w, q.Window())
	}
}

func TestTextDropsWindowsOnly(t *testing.T) {
	q := Parse("orders past:1d -tb:x -between:30d-15d l:env", grammar).At(testNow)
	text := q.Text()
	want := []Term{{Text: "orders"}, {Field: "tb", Text: "x", Negated: true}, {Field: "l", Text: "env"}}
	if !slices.Equal(text.Terms(), want) {
		t.Errorf("Text terms = %+v, want %+v", text.Terms(), want)
	}

	if !text.Window().IsZero() || len(text.hide) != 0 || !text.now.Equal(testNow) {
		t.Errorf("Text keeps windows or loses its instant: %+v", text)
	}
}

func TestInWindowAndHides(t *testing.T) {
	ago := func(d time.Duration) time.Time { return testNow.Add(-d) }
	recent := timedRow{name: "recent", created: ago(40 * day), modified: ago(2 * day)}
	old := timedRow{name: "old", created: ago(20 * day)}
	timeless := timedRow{name: "timeless"}
	untimed := mapRow{"name": "untimed"}

	tests := []struct {
		query string
		row   Row
		want  bool
	}{
		{"orders", untimed, true}, // no window: every row
		{"past:7d", recent, true},
		{"past:7d", old, false},
		{"past:7d", timeless, false},
		{"past:7d", untimed, false},
		{"-between:30d-15d", old, false},
		{"-between:30d-15d", recent, true}, // the primary time is created, outside
		{"-between:30d-15d", timeless, true},
		{"-between:30d-15d", untimed, true},
		{"zzz past:7d", recent, true}, // text is not InWindow's business
	}
	for _, tc := range tests {
		q := Parse(tc.query, grammar).At(testNow)
		if got := q.InWindow(tc.row); got != tc.want {
			name, _ := tc.row.Field("name")
			t.Errorf("%q InWindow(%s) = %v, want %v", tc.query, name, got, tc.want)
		}
	}

	hide := Parse("-between:30d-15d", grammar).At(testNow)
	if !hide.Hides(ago(20*day), time.Time{}) || !hide.Hides(time.Time{}, ago(20*day)) {
		t.Error("Hides misses a primary time in the window")
	}

	if hide.Hides(ago(40*day), ago(20*day)) {
		t.Error("Hides reads the modified time although created is set")
	}

	if hide.Hides(time.Time{}, time.Time{}) || Parse("past:1d", grammar).Hides(ago(20*day), time.Time{}) {
		t.Error("Hides hides an object without times, or without a hide window")
	}
}

// TestTextAndInWindowSplitMatch is the equivalence control: splitting a
// query into its text and its windows changes no row's result.
func TestTextAndInWindowSplitMatch(t *testing.T) {
	ago := func(d time.Duration) time.Time { return testNow.Add(-d) }
	rows := []Row{
		timedRow{name: "new", created: ago(2 * day)},
		timedRow{name: "changed", created: ago(40 * day), modified: ago(20 * day)},
		timedRow{name: "old", created: ago(40 * day), modified: ago(35 * day)},
		timedRow{name: "saved", modified: ago(20 * day)},
		timedRow{name: "timeless"},
		mapRow{"name": "untimed"},
	}
	queries := []string{
		"", "past:7d", "past:30d", "between:30d-15d", "between:30d-15d changed",
		"-past:7d", "-between:30d-15d", "-between:45d-38d", "past:1d between:30d-15d",
		"-new past:30d", "ed -between:30d-15d",
	}
	for _, s := range queries {
		q := Parse(s, grammar).At(testNow)
		for _, r := range rows {
			if got, want := q.Text().Match(r) && q.InWindow(r), q.Match(r); got != want {
				name, _ := r.Field("name")
				t.Errorf("%q on %s: split = %v, Match = %v", s, name, got, want)
			}
		}
	}
}

func TestKeepsUnmatched(t *testing.T) {
	for q, want := range map[string]bool{
		"":                 true,
		"orders":           true,
		"-between:3d-1d":   true,
		"past:1d":          false,
		"ds:sales past:1d": false,
		"-orders past:1d":  false,
		"orders past:1d":   true,
		// A point span adds no term; an intersection no time fits keeps
		// nothing.
		"between:1d-1d":           true,
		"orders between:1d-1d":    true,
		"past:1d between:30d-15d": false,
	} {
		if got := Parse(q, grammar).KeepsUnmatched(); got != want {
			t.Errorf("%q KeepsUnmatched = %v, want %v", q, got, want)
		}
	}
}

// TestWindowMillisecondBounds checks that windows compare at millisecond
// precision, as the catalog does: a time a few microseconds past a bound,
// within its millisecond, is in the window.
func TestWindowMillisecondBounds(t *testing.T) {
	now := testNow.Add(700 * time.Microsecond)
	q := Parse("past:1d", grammar).At(now)
	bound := now.Add(-day)

	in := timedRow{name: "in", created: bound.Truncate(time.Millisecond)}
	out := timedRow{name: "out", created: bound.Truncate(time.Millisecond).Add(-time.Millisecond)}

	if !q.Match(in) || q.Match(out) {
		t.Errorf("at the bound: in %v, out %v", q.Match(in), q.Match(out))
	}
}
