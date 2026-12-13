package search

import (
	"strings"
	"testing"
	"time"
)

// TestNegatedPastIsTheComplement: among rows with a time, -past:1d shows
// exactly the rows past:1d hides; a row created long ago and changed
// recently is shown by past:1d only.
func TestNegatedPastIsTheComplement(t *testing.T) {
	ago := func(d time.Duration) time.Time { return testNow.Add(-d) }
	rows := []timedRow{
		{name: "created5d-changed2h", created: ago(5 * day), modified: ago(2 * time.Hour)},
		{name: "created2h", created: ago(2 * time.Hour)},
		{name: "created5d", created: ago(5 * day)},
		{name: "changed5d", modified: ago(5 * day)},
		{name: "changed2h", modified: ago(2 * time.Hour)},
		{name: "created5d-changed3d", created: ago(5 * day), modified: ago(3 * day)},
		{name: "at-bound", created: ago(day)},
	}

	pos := Parse("past:1d", grammar).At(testNow)
	neg := Parse("-past:1d", grammar).At(testNow)

	for _, r := range rows {
		if p, n := pos.Match(r), neg.Match(r); p == n {
			t.Errorf("%s: past:1d = %v, -past:1d = %v; want exactly one", r.name, p, n)
		}

		// The split (Text + InWindow) and the catalog test (Hides) agree.
		if got, want := neg.Text().Match(r) && neg.InWindow(r), neg.Match(r); got != want {
			t.Errorf("%s: split = %v, Match = %v", r.name, got, want)
		}
	}

	if !neg.Hides(ago(5*day), ago(2*time.Hour)) || neg.Hides(ago(5*day), ago(3*day)) {
		t.Error("Hides does not apply -past: to either time")
	}

	// -past:1d -past:3d hides the last three days.
	if Parse("-past:1d -past:3d", grammar).At(testNow).Match(rows[5]) {
		t.Error("the longer -past: span does not hide a row changed 3 days ago")
	}

	// -between: keeps its meaning, also when it ends now: it hides by
	// creation time (else modification time), and rows without times stay.
	between := Parse("-between:1d-0d", grammar).At(testNow)
	for _, r := range []Row{
		timedRow{name: "created10d-changed2h", created: ago(10 * day), modified: ago(2 * time.Hour)},
		timedRow{name: "timeless"},
		mapRow{"name": "untimed"},
	} {
		if !between.Match(r) || !between.InWindow(r) {
			name, _ := r.Field("name")
			t.Errorf("-between:1d-0d hid %s", name)
		}
	}

	if between.Match(timedRow{name: "created2h", created: ago(2 * time.Hour)}) {
		t.Error("-between:1d-0d kept a row created in it")
	}

	if between.Window() != (Window{}) {
		t.Errorf("-between:1d-0d window = %+v, want none (a hide window)", between.Window())
	}
}

func TestParseScanIsLinear(t *testing.T) {
	var n int

	scanned = func(k int) { n += k }
	t.Cleanup(func() { scanned = nil })

	// Under the cap: the whole input is read, each byte a bounded number
	// of times.
	for _, input := range []string{
		strings.Repeat("a: ", MaxInputBytes/3),
		strings.Repeat("aa", MaxInputBytes/2),
		strings.Repeat("tb:x ", MaxInputBytes/5),
		strings.Repeat("a", MaxInputBytes-2) + ":b",
	} {
		n = 0
		Parse(input, grammar)

		if n > 2*len(input) {
			t.Errorf("Parse(%.12q… %d bytes) scanned %d bytes, want at most %d", input, len(input), n, 2*len(input))
		}

		n = 0
		Extract(input, grammar, func(Term) bool { return false })

		if n > 2*len(input) {
			t.Errorf("Extract(%.12q… %d bytes) scanned %d bytes, want at most %d", input, len(input), n, 2*len(input))
		}
	}

	// Past the cap: 64 KiB of a: tokens reads no more than the cap.
	n = 0
	q := Parse(strings.Repeat("a: ", 64<<10/3), grammar)

	if n > 2*MaxInputBytes {
		t.Errorf("64 KiB input scanned %d bytes, want at most %d", n, 2*MaxInputBytes)
	}

	if !q.Cut() {
		t.Error("64 KiB input is not marked cut")
	}
}

func TestParseCapsInput(t *testing.T) {
	under := strings.Repeat("ab ", MaxInputBytes/3) // just under the cap
	if len(under) > MaxInputBytes {
		t.Fatal("control is over the cap")
	}

	if q := Parse(under, grammar); q.Cut() || len(q.Terms()) != MaxInputBytes/3 {
		t.Errorf("under the cap: Cut = %v, %d terms", q.Cut(), len(q.Terms()))
	}

	// Trailing space past the cap is not a cut.
	if q := Parse(under+strings.Repeat(" ", MaxInputBytes), grammar); q.Cut() {
		t.Error("trailing space past the cap reads as a cut")
	}

	over := strings.Repeat("x", MaxInputBytes) + " tb:orders"
	q := Parse(over, grammar)

	if !q.Cut() || len(q.Terms()) != 1 || q.Terms()[0].Field != "" {
		t.Errorf("over the cap: Cut = %v, terms %+v; want the first word only", q.Cut(), q.Terms())
	}

	// A multi-byte rune across the cap is not split.
	q = Parse(strings.Repeat("x", MaxInputBytes-1)+"é tail", grammar)
	if !q.Cut() || q.Terms()[0].Text != strings.Repeat("x", MaxInputBytes-1) {
		t.Errorf("rune at the cap: Cut = %v, text ends %q", q.Cut(), q.Terms()[0].Text[MaxInputBytes-4:])
	}

	box := Box{Kinds: Jobs, Noun: "jobs"}
	if got, want := box.Note(q), "Text past 4 KB is ignored"; got != want {
		t.Errorf("Note = %q, want %q", got, want)
	}

	if got, want := box.Note(Parse(over+" w:x", grammar)), "Text past 4 KB is ignored"; got != want {
		t.Errorf("Note = %q, want %q (w: is past the cap)", got, want)
	}

	if got := box.Note(Parse(under, grammar)); got != "" {
		t.Errorf("Note under the cap = %q", got)
	}

	// Extract keeps the text past the cap as typed.
	rest, taken := Extract("-j: "+over, grammar, func(t Term) bool { return t.Field == "j" })
	if len(taken) != 1 || !strings.HasSuffix(rest, " tb:orders") {
		t.Errorf("Extract past the cap: taken %v, rest ends %q", taken, rest[len(rest)-12:])
	}
}
