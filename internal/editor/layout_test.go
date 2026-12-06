package editor

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/paulourio/bqlang/formatter"
)

// layoutAt lays out the last line of text, as the page asks after typing
// at its end.
func layoutAt(t *testing.T, text string, mode LayoutMode, opts *formatter.PrintOptions) LayoutReply {
	t.Helper()

	var m TextMirror
	m.full("doc", 1, 7, text)

	start := strings.LastIndexByte(text, '\n') + 1
	off16 := len(utf16.Encode([]rune(text[:start])))

	w, why := m.LayoutWindow("doc", 1, 7, off16)
	if why != "" {
		t.Fatalf("LayoutWindow: %s", why)
	}

	return Layout(w, mode, opts)
}

func TestLayoutModes(t *testing.T) {
	cases := []struct {
		name, text string
		mode       LayoutMode
		move       bool
		column     int
	}{
		{"enter after select item", "SELECT abc\n", LayoutEnter, true, 7},
		{"enter keeps text split off", "SELECT abc\n  xyz", LayoutEnter, true, 7},
		{"from goes to the river", "SELECT abc\n       FROM ", LayoutWord, true, 2},
		{"lowercase keyword", "select abc\n       from ", LayoutWord, true, 2},
		{"plain word stays", "SELECT abc\n  xyz ", LayoutWord, false, 7},
		{"where under a from", "SELECT abc\n  FROM t\nWHERE ", LayoutWord, true, 1},
		// ")" goes under the WHERE operand that opened it, not the inner query.
		{"closing paren", "SELECT *\n  FROM t\n WHERE a IN (\n         SELECT a\n           FROM z\n)", LayoutWord, true, 7},
		{"after a statement", "SELECT 1;\n", LayoutEnter, true, 0},
		{"stops never move", "SELECT abc\n       FROM ", LayoutStops, false, 2},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := layoutAt(t, c.text, c.mode, nil)
			if !r.OK || r.Move != c.move || r.Column != c.column {
				t.Fatalf("got ok=%v move=%v column=%d (%s), want move=%v column=%d", r.OK, r.Move, r.Column, r.Why, c.move, c.column)
			}

			if !slices.Contains(r.Stops, r.Column) || !slices.IsSorted(r.Stops) {
				t.Fatalf("stops %v must be ascending and hold column %d", r.Stops, r.Column)
			}
		})
	}
}

// The project's format options reach LineLayout: a CASE body indents by
// the configured indentation.
func TestLayoutFollowsOptions(t *testing.T) {
	text := "SELECT CASE\n"

	two := layoutAt(t, text, LayoutEnter, nil)

	opts := formatter.DefaultPrintOptions()
	opts.Indentation = 4
	four := layoutAt(t, text, LayoutEnter, opts)

	if !two.OK || !four.OK || four.Column-two.Column != 2 {
		t.Fatalf("indentation 2 gave %d, 4 gave %d (%s %s); want 2 columns apart", two.Column, four.Column, two.Why, four.Why)
	}
}

func TestLayoutNoOpinion(t *testing.T) {
	for _, text := range []string{
		"",                         // no code before the line
		"SELECT '''unclosed\n",     // inside a triple-quoted string
		"SELECT 1 /* open\n",       // inside a comment
		"SELECT abc\n-- note here", // the line starts with a comment
	} {
		if r := layoutAt(t, text, LayoutEnter, nil); r.OK {
			t.Errorf("%q: got column %d, want no opinion", text, r.Column)
		}
	}
}

func TestLayoutWindowChecks(t *testing.T) {
	var m TextMirror
	m.full("doc", 1, 7, "SELECT ä😀\nFROM t")

	// "SELECT ä😀\n" is 11 UTF-16 units (😀 takes two) and 14 bytes.
	w, why := m.LayoutWindow("doc", 1, 7, 11)
	if why != "" || w.Line != 14 || w.Text != "SELECT ä😀\nFROM t" || w.Cut {
		t.Fatalf("got %+v (%s)", w, why)
	}

	for _, c := range []struct {
		doc            string
		epoch, version int64
		off            int
	}{
		{"other", 1, 7, 11},
		{"doc", 2, 7, 11},
		{"doc", 1, 8, 11},
		{"doc", 1, 7, 3},  // mid-line
		{"doc", 1, 7, 99}, // past the end
		{"doc", 1, 7, 10}, // inside the surrogate pair
	} {
		if _, why := m.LayoutWindow(c.doc, c.epoch, c.version, c.off); why == "" {
			t.Errorf("%+v: got a window, want a refusal", c)
		}
	}

	m.Forget()

	if _, why := m.LayoutWindow("doc", 1, 7, 11); why == "" {
		t.Error("a mirror out of step gave a window")
	}
}

// The target line is copied only up to maxLayoutHead bytes.
func TestLayoutWindowHead(t *testing.T) {
	var m TextMirror
	m.full("doc", 1, 1, "SELECT a\n"+strings.Repeat("x", 3*maxLayoutHead))

	w, why := m.LayoutWindow("doc", 1, 1, 9)
	if why != "" || len(w.Text)-w.Line != maxLayoutHead {
		t.Fatalf("head of %d bytes (%s), want %d", len(w.Text)-w.Line, why, maxLayoutHead)
	}
}

// Past formatter.MaxLineLayoutBytes the window is cut and LineLayout reads
// from the last top-level statement start inside it; just under the bound
// it reads from the start of the text.
func TestLayoutBound(t *testing.T) {
	const tail = "SELECT abc\n       FROM "

	filler := func(n int) string {
		line := "SELECT 1;\n"
		return strings.Repeat(line, n/len(line)+1)[:n/len(line)*len(line)]
	}

	under := filler(formatter.MaxLineLayoutBytes - len("SELECT abc\n") - 64)
	over := filler(formatter.MaxLineLayoutBytes + 4096)

	for _, c := range []struct {
		name, text string
		cut        bool
	}{
		{"under the bound", under + tail, false},
		{"over the bound", over + tail, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var m TextMirror
			m.full("doc", 1, 1, c.text)

			start := strings.LastIndexByte(c.text, '\n') + 1

			w, why := m.LayoutWindow("doc", 1, 1, start)
			if why != "" || w.Cut != c.cut {
				t.Fatalf("cut=%v (%s), want %v", w.Cut, why, c.cut)
			}

			if r := Layout(w, LayoutWord, nil); !r.OK || !r.Move || r.Column != 2 {
				t.Fatalf("got %+v, want FROM at column 2", r)
			}
		})
	}

	// Over the bound with no statement start in the window: no opinion,
	// with the reason.
	text := "SELECT\n" + strings.Repeat("  a,\n", formatter.MaxLineLayoutBytes/5+10) + "  b\n  FROM "

	var m TextMirror
	m.full("doc", 1, 1, text)

	w, _ := m.LayoutWindow("doc", 1, 1, strings.LastIndexByte(text, '\n')+1)
	if r := Layout(w, LayoutWord, nil); r.OK || r.Why == "" {
		t.Fatalf("got %+v, want no opinion with a reason", r)
	}
}

func TestStatementStart(t *testing.T) {
	cases := []struct {
		text string
		want int
		ok   bool
	}{
		// The window's first (cut) line never starts a statement.
		{"x;\nSELECT 1\n", 0, false},
		{"cut\nSELECT 1;\nSELECT 2\n  FROM t\n", 14, true},
		// An indented line after ";" is inside a block: keep looking.
		{"cut\nBEGIN\n  SELECT 1;\n  SELECT 2\n", 0, false},
		{"cut\nSELECT 0;\nBEGIN\n  SELECT 1;\n  SELECT 2\n", 14, true},
		// A trailing space after ";" still ends the statement.
		{"cut\nSELECT 1;  \r\nSELECT 2\n", 17, true},
	}

	for _, c := range cases {
		got, ok := statementStart(c.text, len(c.text))
		if got != c.want || ok != c.ok {
			t.Errorf("%q: got %d %v, want %d %v", c.text, got, ok, c.want, c.ok)
		}
	}
}
