package ui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/editor"
)

// utf16Column turns bqconfig's 1-based UTF-8 byte column into Monaco's
// 1-based UTF-16 column: é is 2 bytes and 1 unit, 😀 is 4 bytes and 2
// units, a column past the line lands after its last character, and an
// invalid byte counts as one unit.
func TestUTF16ColumnCountsCodeUnits(t *testing.T) {
	cases := []struct {
		name string
		line string
		col  int
		want int
	}{
		{"ascii", "abc = 1", 5, 5},
		{"ascii first", "abc", 1, 1},
		{"after é", "é = 1", 3, 2},
		{"after emoji", "😀x", 5, 3},
		{"after both", `x = "é😀";`, 13, 10},
		{"inside emoji", "😀x", 3, 3},
		{"past the end", "é", 40, 2},
		{"zero", "abc", 0, 1},
		{"invalid bytes", "\xff\xfex", 3, 3},
		{"empty line", "", 7, 1},
	}

	for _, c := range cases {
		if got := utf16Column([]byte(c.line), c.col); got != c.want {
			t.Errorf("%s: utf16Column(%q, %d) = %d, want %d", c.name, c.line, c.col, got, c.want)
		}
	}
}

// A problem bqconfig reports after accented and emoji characters keeps
// its line and gets the UTF-16 column, so the underline starts at the
// character the problem is about. An ASCII line keeps bqconfig's column
// (control).
func TestSettingsMarkersUseUTF16Columns(t *testing.T) {
	for _, c := range []struct {
		text string
		want int
	}{
		{"# heading\nx = \"é😀\"; y = 1\n", 10},
		{"# heading\r\nx = \"abc\"; y = 1\r\n", 10},
	} {
		data := []byte(c.text)

		problems := bqconfig.CheckFile("/tmp/config.toml", data)
		if len(problems) == 0 || problems[0].Line != 2 {
			t.Fatalf("%q: bqconfig problems %+v, want one on line 2", c.text, problems)
		}

		m := markers(data, problems)
		if len(m) != len(problems) || m[0].Line != 2 || m[0].Column != c.want {
			t.Errorf("%q: markers %+v, want line 2 column %d", c.text, m, c.want)
		}
	}

	// A problem on a line the text does not have keeps its column.
	m := markers([]byte("a\n"), []bqconfig.Problem{{Line: 5, Column: 7}})
	if len(m) != 1 || m[0].Column != 7 {
		t.Errorf("problem past the last line: markers %+v, want column 7", m)
	}
}

// markersBudget bounds one markers call over markersProblems problems. A
// walk over the text takes milliseconds; one walk per problem took 43 s
// for this many in a 1 MiB file.
const (
	markersProblems = 80_000
	markersBudget   = 2 * time.Second
)

// timedMarkers runs markers in a goroutine and fails the test when it
// passes markersBudget (a quadratic walk would run on for minutes).
func timedMarkers(t *testing.T, text []byte, problems []bqconfig.Problem) []editor.Marker {
	t.Helper()

	done := make(chan []editor.Marker, 1)

	go func() { done <- markers(text, problems) }()

	select {
	case m := <-done:
		return m
	case <-time.After(markersBudget):
		t.Fatalf("markers over %d problems in %d bytes took over %v: not linear in the text", len(problems), len(text), markersBudget)

		return nil
	}
}

// Settings converts every problem of a 1 MiB file with 80,000 unknown keys
// (one per line, then all on one line) within a fixed budget: the text is
// walked once, not once per problem. Problems out of order and a small
// file (the control) convert the same way.
func TestSettingsMarkersStayLinear(t *testing.T) {
	for _, n := range []int{100, markersProblems} {
		var text []byte

		problems := make([]bqconfig.Problem, n)

		for i := range n {
			problems[i] = bqconfig.Problem{Line: i + 1, Column: 7, Message: "unknown option"} // the byte after "é😀"
			text = fmt.Appendf(text, "é😀k%06d = 1\n", i)
		}

		slices.Reverse(problems) // the walk must not depend on bqconfig's order

		m := timedMarkers(t, text, problems)
		for i, mk := range m {
			if mk.Line != problems[i].Line || mk.Column != 4 { // "é😀": 6 bytes, 3 units
				t.Fatalf("n=%d: marker %d = %+v, want line %d column 4", n, i, mk, problems[i].Line)
			}
		}

		// All on one line: an inline table holding every key.
		line := []byte("ui = {")
		cols := make([]int, n)

		for i := range n {
			line = append(line, " é😀"...)
			cols[i] = len(line) + 1 // the byte after the emoji

			line = append(line, ',')
		}

		one := make([]bqconfig.Problem, n)
		for i := range n {
			one[n-1-i] = bqconfig.Problem{Line: 1, Column: cols[i]}
		}

		m = timedMarkers(t, append(line, "}\n"...), one)
		for i, mk := range m {
			k := n - 1 - i
			if want := 11 + 5*k; mk.Column != want { // "ui = {" 6 units, each " é😀," 5, then " é😀" 4
				t.Fatalf("n=%d one line: marker of key %d at column %d, want %d", n, k, mk.Column, want)
			}
		}
	}
}
