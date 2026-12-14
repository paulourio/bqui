package editor

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/paulourio/bqlang/bqconfig"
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

// Non-ASCII text before the line counts one column per character (a rune,
// as formatter.Layout's Column is defined), not per UTF-8 byte or UTF-16
// unit: after SELECT ('…' + the operand column is one indentation inside
// the parenthesis whatever the literal holds, and after a comment of four
// emoji (two UTF-16 units each) or three CJK characters SELECT's operand
// column moves by four or three. ASCII is the control.
func TestLayoutNonASCIIColumns(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		column    int
		stops     []int
	}{
		{"ascii", "SELECT ('abcd' +\n", 9, []int{0, 7, 9}},
		{"accent", "SELECT ('café' +\n", 9, []int{0, 7, 9}},
		{"cjk", "SELECT ('日本語' +\n", 9, []int{0, 7, 9}},
		{"emoji", "SELECT ('😀😀😀😀' +\n", 9, []int{0, 7, 9}},
		{"ascii comment", "/* abcd */ SELECT a,\n", 18, []int{0, 11, 18}},
		{"emoji comment", "/* 😀😀😀😀 */ SELECT a,\n", 18, []int{0, 11, 18}},
		{"cjk comment", "/* 日本語 */ SELECT a,\n", 17, []int{0, 10, 17}},
	} {
		r := layoutAt(t, tc.sql, LayoutEnter, nil)
		if !r.OK || r.Column != tc.column || !slices.Equal(r.Stops, tc.stops) {
			t.Errorf("%s: OK=%v column %d stops %v (%s); want column %d stops %v", tc.name, r.OK, r.Column, r.Stops, r.Why, tc.column, tc.stops)
		}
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

func layoutAtOffset(t *testing.T, text string, lineStart int, mode LayoutMode) (LayoutWindow, LayoutReply) {
	t.Helper()

	var m TextMirror
	m.full("doc", 1, 7, text)

	off16 := len(utf16.Encode([]rune(text[:lineStart])))

	w, why := m.LayoutWindow("doc", 1, 7, off16)
	if why != "" {
		t.Fatalf("LayoutWindow: %s", why)
	}

	return w, Layout(w, mode, nil)
}

func TestLayoutFileDirectives(t *testing.T) {
	t.Run("header indentation overrides default and base opts", func(t *testing.T) {
		text := "-- bqlang: format.indentation = 4\nSELECT CASE\n"
		r := layoutAt(t, text, LayoutEnter, nil)
		if !r.OK || r.Column != 11 {
			t.Fatalf("got ok=%v col=%d (%s), want col=11", r.OK, r.Column, r.Why)
		}

		base := formatter.DefaultPrintOptions()
		base.Indentation = 2
		r2 := layoutAt(t, text, LayoutEnter, base)
		if !r2.OK || r2.Column != 11 {
			t.Fatalf("with base opts: got ok=%v col=%d (%s), want col=11", r2.OK, r2.Column, r2.Why)
		}
	})

	t.Run("case-insensitive marker", func(t *testing.T) {
		text := "-- BQLANG: format.indentation = 4\nSELECT CASE\n"
		r := layoutAt(t, text, LayoutEnter, nil)
		if !r.OK || r.Column != 11 {
			t.Fatalf("got ok=%v col=%d (%s), want col=11", r.OK, r.Column, r.Why)
		}
	})

	t.Run("file footer directive applies to earlier statement", func(t *testing.T) {
		target := "SELECT CASE\n"
		text := target + ";\n\n-- bqlang: format.indentation = 4\n"
		_, r := layoutAtOffset(t, text, strings.IndexByte(text, '\n')+1, LayoutEnter)
		if !r.OK || r.Column != 11 {
			t.Fatalf("got ok=%v col=%d (%s), want col=11", r.OK, r.Column, r.Why)
		}
	})

	t.Run("align_logical_with_clauses false and preserves other base opts", func(t *testing.T) {
		text := "-- bqlang: format.align_logical_with_clauses = false\nSELECT a\n  FROM t\n WHERE x = 1\n       AND "
		r := layoutAt(t, text, LayoutEnter, nil)
		if !r.OK || r.Column != 7 {
			t.Fatalf("LayoutEnter got ok=%v col=%d (%s), want col=7", r.OK, r.Column, r.Why)
		}

		// With align_logical_with_clauses=false, AND lands at the operand
		// column (7) where an empty line also lands, so LayoutWord does not move.
		rw := layoutAt(t, text, LayoutWord, nil)
		if !rw.OK || rw.Move || rw.Column != 7 {
			t.Fatalf("LayoutWord got ok=%v move=%v col=%d (%s), want move=false col=7", rw.OK, rw.Move, rw.Column, rw.Why)
		}

		// Base IndentCaseWhen=false survives alongside a directive for another key.
		base := formatter.DefaultPrintOptions()
		base.IndentCaseWhen = false
		text2 := "-- bqlang: format.indentation = 4\nSELECT CASE\n"
		r2 := layoutAt(t, text2, LayoutEnter, base)
		if !r2.OK || r2.Column != 7 {
			t.Fatalf("IndentCaseWhen=false with indentation=4 got col=%d, want 7", r2.Column)
		}
	})

	t.Run("invalid directive falls back to base opts", func(t *testing.T) {
		base := formatter.DefaultPrintOptions()
		base.Indentation = 3
		text := "-- bqlang: format.indentation = -5\nSELECT CASE\n"
		r := layoutAt(t, text, LayoutEnter, base)
		if !r.OK || r.Column != 10 {
			t.Fatalf("got ok=%v col=%d (%s), want col=10", r.OK, r.Column, r.Why)
		}
	})
}

func TestLayoutStatementDirectives(t *testing.T) {
	text := strings.Join([]string{
		"SELECT 1;",
		"-- bqlang: format.indentation = 4",
		"SELECT CASE",
		"",
		"END;",
		"SELECT CASE",
		"",
	}, "\n")

	// Find each empty target line inside its statement.
	lines := strings.Split(text, "\n")
	offsets := make([]int, len(lines))
	pos := 0
	for i, l := range lines {
		offsets[i] = pos
		pos += len(l) + 1
	}

	// Line 3 is inside stmt 1 (directive indentation 4 -> col 11).
	if _, r := layoutAtOffset(t, text, offsets[3], LayoutEnter); !r.OK || r.Column != 11 {
		t.Fatalf("stmt 1: got ok=%v col=%d (%s), want 11", r.OK, r.Column, r.Why)
	}
	// Line 6 is inside stmt 2 (back to default indentation 2 -> col 9).
	if _, r := layoutAtOffset(t, text, offsets[6], LayoutEnter); !r.OK || r.Column != 9 {
		t.Fatalf("stmt 2: got ok=%v col=%d (%s), want 9", r.OK, r.Column, r.Why)
	}

	// Cursor inside stmt 0 when stmt 1 carries the directive keeps default indentation.
	textStmt0 := strings.Join([]string{
		"SELECT CASE",
		"",
		"END;",
		"-- bqlang: format.indentation = 4",
		"SELECT CASE",
		"",
	}, "\n")
	if _, r := layoutAtOffset(t, textStmt0, len("SELECT CASE\n"), LayoutEnter); !r.OK || r.Column != 9 {
		t.Fatalf("stmt 0: got ok=%v col=%d (%s), want 9", r.OK, r.Column, r.Why)
	}

	// LayoutWord on stmt 1 honors per-statement align_logical_with_clauses = false
	// while stmt 0 still aligns AND to WHERE at column 3.
	wordText := strings.Join([]string{
		"SELECT a",
		"  FROM t",
		" WHERE x = 1",
		"       AND y = 2;",
		"-- bqlang: format.align_logical_with_clauses = false",
		"SELECT a",
		"  FROM t",
		" WHERE x = 1",
		"       AND ",
	}, "\n")
	stmt0And := strings.Index(wordText, "       AND y = 2;")
	if _, r := layoutAtOffset(t, wordText, stmt0And, LayoutWord); !r.OK || !r.Move || r.Column != 3 {
		t.Fatalf("stmt 0 LayoutWord: got ok=%v move=%v col=%d, want move=true col=3", r.OK, r.Move, r.Column)
	}
	stmt1And := strings.LastIndexByte(wordText, '\n') + 1
	if _, r := layoutAtOffset(t, wordText, stmt1And, LayoutWord); !r.OK || r.Move || r.Column != 7 {
		t.Fatalf("stmt 1 LayoutWord: got ok=%v move=%v col=%d, want move=false col=7", r.OK, r.Move, r.Column)
	}

	// Semicolons inside strings and procedural BEGIN...END blocks do not shift statement index.
	complexText := strings.Join([]string{
		"SELECT ';' FROM t;",
		"BEGIN",
		"  SELECT CASE WHEN 1 THEN 2 END;",
		"  SELECT 1;",
		"END;",
		"-- bqlang: format.indentation = 4",
		"SELECT CASE",
		"",
	}, "\n")
	r := layoutAt(t, complexText, LayoutEnter, nil)
	if !r.OK || r.Column != 11 {
		t.Fatalf("after string and BEGIN..END block: got ok=%v col=%d (%s), want 11", r.OK, r.Column, r.Why)
	}
}

func TestLayoutLargeFileDirectives(t *testing.T) {
	const fillerLine = "SELECT 1;\n"
	over := strings.Repeat(fillerLine, (formatter.MaxLineLayoutBytes+4096)/len(fillerLine))
	under := strings.Repeat(fillerLine, (formatter.MaxLineLayoutBytes-256)/len(fillerLine))

	t.Run("top-of-file directive preserved past 1 MiB", func(t *testing.T) {
		for _, tc := range []struct {
			name, body string
			wantCut    bool
		}{
			{"under bound", under, false},
			{"over bound", over, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				text := "-- bqlang: format.indentation = 4\n" + tc.body + "SELECT CASE\n"
				w, r := layoutAtOffset(t, text, strings.LastIndexByte(text, '\n')+1, LayoutEnter)
				if w.Cut != tc.wantCut || w.Source == "" {
					t.Fatalf("cut=%v (want %v), source empty=%v", w.Cut, tc.wantCut, w.Source == "")
				}
				if !r.OK || r.Column != 11 {
					t.Fatalf("got ok=%v col=%d (%s), want col=11", r.OK, r.Column, r.Why)
				}
			})
		}
	})

	t.Run("per-statement directive past 1 MiB", func(t *testing.T) {
		text := over + "-- bqlang: format.indentation = 4\nSELECT CASE\n"
		w, r := layoutAtOffset(t, text, strings.LastIndexByte(text, '\n')+1, LayoutEnter)
		if !w.Cut || w.Source == "" {
			t.Fatalf("expected cut=true and non-empty Source, got cut=%v sourceLen=%d", w.Cut, len(w.Source))
		}
		if !r.OK || r.Column != 11 {
			t.Fatalf("got ok=%v col=%d (%s), want col=11", r.OK, r.Column, r.Why)
		}
	})
}

func TestLayoutNoDirectiveFastPath(t *testing.T) {
	text := "SELECT '2026-01-01 00:00:00', 'bq: note'\n  FROM t;\nSELECT CASE\n"
	w, r := layoutAtOffset(t, text, strings.LastIndexByte(text, '\n')+1, LayoutEnter)
	if w.Source != "" || !w.DirectivesChecked {
		t.Fatalf("expected fast path (Source=%q, DirectivesChecked=%v)", w.Source, w.DirectivesChecked)
	}
	if !r.OK || r.Column != 9 {
		t.Fatalf("got ok=%v col=%d (%s), want col=9", r.OK, r.Column, r.Why)
	}
}

// Upstream boundary: github.com/paulourio/bqlang@v1.21.0/formatter/linelayout.go
// (initialColumnAt lines 262-284, advanceCol lines 420-429) counts '\t' on
// preceding lines as 1 column via runeLen. bqui preserves tabs in TextMirror
// without rewriting the document and handles target-line tab stops in
// bqui-align.js.
func TestLayoutUpstreamPrecedingTabBoundary(t *testing.T) {
	text := "\tSELECT abc\n"
	w, r := layoutAtOffset(t, text, strings.LastIndexByte(text, '\n')+1, LayoutEnter)
	if w.Text != text {
		t.Fatalf("mirror rewrote document tabs: got %q, want %q", w.Text, text)
	}
	// With TabSize unset (0), preceding "\t" counts as 1 column -> 1 + len("SELECT ") = 8.
	if !r.OK || r.Column != 8 {
		t.Fatalf("TabSize=0 LineLayout returned ok=%v column=%d (%s), want 8", r.OK, r.Column, r.Why)
	}

	// With TabSize set (>1), preceding-line tabs expand on the detached copy
	// without mutating TextMirror: "\tSELECT a\n\tFROM " aligns FROM under SELECT.
	for _, tc := range []struct {
		tabSize    int
		wantFrom   int
		wantSelect int
	}{
		{tabSize: 2, wantFrom: 4, wantSelect: 9},
		{tabSize: 4, wantFrom: 6, wantSelect: 11},
		{tabSize: 8, wantFrom: 10, wantSelect: 15},
	} {
		doc := "\tSELECT a\n\tFROM "
		var m TextMirror
		m.full("doc", 1, 7, doc)
		lineStart := strings.LastIndexByte(doc, '\n') + 1
		win, why := m.LayoutWindow("doc", 1, 7, lineStart)
		if why != "" {
			t.Fatalf("tabSize=%d LayoutWindow: %s", tc.tabSize, why)
		}
		if win.Text != doc {
			t.Fatalf("tabSize=%d mirror mutated tabs: %q", tc.tabSize, win.Text)
		}
		win.TabSize = tc.tabSize
		rf := Layout(win, LayoutWord, nil)
		if !rf.OK || !rf.Move || rf.Column != tc.wantFrom {
			t.Fatalf("tabSize=%d FROM got %+v, want move=true col=%d", tc.tabSize, rf, tc.wantFrom)
		}

		enterDoc := "\tSELECT a\n"
		m.full("doc", 1, 8, enterDoc)
		ew, why := m.LayoutWindow("doc", 1, 8, len(enterDoc))
		if why != "" {
			t.Fatalf("tabSize=%d enter LayoutWindow: %s", tc.tabSize, why)
		}
		ew.TabSize = tc.tabSize
		re := Layout(ew, LayoutEnter, nil)
		if !re.OK || !re.Move || re.Column != tc.wantSelect {
			t.Fatalf("tabSize=%d Enter got %+v, want move=true col=%d", tc.tabSize, re, tc.wantSelect)
		}
	}

	// Target-line tabs: "  SELECT abc\n\t\t" yields stops [0, 2, 9] so bqui-align.js
	// moves Backspace from visual col 4 (\t\t at tabSize=2) to stop 2 (not 0).
	tabTarget := "  SELECT abc\n\t\t"
	_, rStops := layoutAtOffset(t, tabTarget, strings.LastIndexByte(tabTarget, '\n')+1, LayoutStops)
	if !rStops.OK || !slices.Equal(rStops.Stops, []int{0, 2, 9}) {
		t.Fatalf("tab target stops: got ok=%v stops=%v, want [0 2 9]", rStops.OK, rStops.Stops)
	}
}

func TestLayoutCanonicalStatementDirectives(t *testing.T) {
	cfg := bqconfig.DefaultLoadedConfig()
	cfg.PrintOptions.Indentation = 2

	cases := []struct {
		name   string
		prefix string
	}{
		{
			name:   "nested_case_expr_inside_begin_end",
			prefix: "BEGIN\n  SELECT CASE WHEN x = 1 THEN CASE WHEN y = 1 THEN 10 END END;\nEND;\n",
		},
		{
			name:   "procedural_case_stmt_inside_begin_end",
			prefix: "BEGIN\n  CASE x WHEN 1 THEN SELECT 1; END CASE;\nEND;\n",
		},
		{
			name:   "column_or_alias_named_begin",
			prefix: "SELECT 1 AS begin;\n",
		},
		{
			name:   "standalone_begin_transaction_stmt",
			prefix: "BEGIN;\n",
		},
		{
			name:   "comment_between_end_and_if",
			prefix: "BEGIN\n  IF x THEN SELECT 1; END /* c */ IF;\nEND;\n",
		},
		{
			name:   "backtick_loop_label",
			prefix: "`lbl`: LOOP\n  SELECT 1;\nEND LOOP;\n",
		},
		{
			name:   "jinja_if_block_with_inner_semicolon",
			prefix: "{% if cond %}\nSELECT 1;\n{% endif %};\n",
		},
		{
			name:   "unclosed_single_line_quote_before_semicolon",
			prefix: "SELECT 'unclosed\n;\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.prefix + "-- bqlang: format.indentation = 4\nSELECT CASE\n"
			got := layoutAt(t, doc, LayoutEnter, cfg.PrintOptions)
			if !got.OK || got.Column != 11 {
				t.Fatalf("got ok=%v col=%d (%s), want col=11", got.OK, got.Column, got.Why)
			}
		})
	}
}

func TestLayoutFormatSkipAndOffDirectives(t *testing.T) {
	opts := formatter.DefaultPrintOptions()

	for _, tc := range []struct {
		name string
		doc  string
	}{
		{
			name: "file_format_skip",
			doc:  "-- bqlang: format skip\nSELECT   abc\n       FROM ",
		},
		{
			name: "statement_format_skip",
			doc:  "SELECT 1;\n-- bqlang: format skip\nSELECT   abc\n       FROM ",
		},
		{
			name: "region_format_off",
			doc:  "-- bqlang: format off\nSELECT   abc\n       FROM ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := layoutAt(t, tc.doc, LayoutWord, opts)
			if got.OK || got.Move {
				t.Fatalf("expected format-disabled line to stay unmoved (OK=false), got %+v", got)
			}
		})
	}

	// Control: after `-- bqlang: format on` or after a statement-scoped `format skip`, alignment resumes.
	resumed := strings.Join([]string{
		"SELECT 1;",
		"-- bqlang: format skip",
		"SELECT   abc",
		"       FROM t;",
		"SELECT abc",
		"       FROM ",
	}, "\n")
	if got := layoutAt(t, resumed, LayoutWord, opts); !got.OK || !got.Move || got.Column != 2 {
		t.Fatalf("after skipped statement: got %+v, want move=true col=2", got)
	}

	resumedOn := strings.Join([]string{
		"-- bqlang: format off",
		"SELECT   abc FROM t;",
		"-- bqlang: format on",
		"SELECT abc",
		"       FROM ",
	}, "\n")
	if got := layoutAt(t, resumedOn, LayoutWord, opts); !got.OK || !got.Move || got.Column != 2 {
		t.Fatalf("after format on: got %+v, want move=true col=2", got)
	}
}

func TestLayoutDirectiveSourceBound(t *testing.T) {
	const (
		stmtLine = "SELECT 1;\n"
		target   = "SELECT CASE\n"
		footer   = ";\n\n-- bqlang: format.indentation = 4\n"
	)

	// Control just under MaxDirectiveSourceBytes: full-document footer directive resolves.
	underBodyLen := MaxDirectiveSourceBytes - len(target) - len(footer) - 64
	underBody := strings.Repeat(stmtLine, underBodyLen/len(stmtLine))
	underDoc := target + underBody + footer
	if len(underDoc) > MaxDirectiveSourceBytes {
		t.Fatalf("underDoc len=%d > MaxDirectiveSourceBytes=%d", len(underDoc), MaxDirectiveSourceBytes)
	}

	wUnder, rUnder := layoutAtOffset(t, underDoc, len("SELECT CASE\n"), LayoutEnter)
	if wUnder.OverDirectiveBound || wUnder.Source == "" {
		t.Fatalf("under bound: OverDirectiveBound=%v sourceLen=%d", wUnder.OverDirectiveBound, len(wUnder.Source))
	}
	if !rUnder.OK || rUnder.Column != 11 {
		t.Fatalf("under bound footer directive: got ok=%v col=%d (%s), want 11", rUnder.OK, rUnder.Column, rUnder.Why)
	}

	// Crossing MaxDirectiveSourceBytes: w.Source is not copied/scanned across multi-MiB,
	// degrading footer past 2 MiB to base opts while header and in-window directives work.
	overBody := strings.Repeat(stmtLine, (MaxDirectiveSourceBytes+65536)/len(stmtLine))
	overFooterDoc := target + overBody + footer
	wOver, rOver := layoutAtOffset(t, overFooterDoc, len("SELECT CASE\n"), LayoutEnter)
	if !wOver.OverDirectiveBound || wOver.Source != "" {
		t.Fatalf("over bound: OverDirectiveBound=%v sourceLen=%d", wOver.OverDirectiveBound, len(wOver.Source))
	}
	if !rOver.OK || rOver.Column != 9 {
		t.Fatalf("over bound footer fallback: got ok=%v col=%d (%s), want 9", rOver.OK, rOver.Column, rOver.Why)
	}

	// Header directive at top of >2 MiB document still applies at EOF without copying full Source.
	overHeaderDoc := "-- bqlang: format.indentation = 4\n" + overBody + target
	wHdr, rHdr := layoutAtOffset(t, overHeaderDoc, strings.LastIndexByte(overHeaderDoc, '\n')+1, LayoutEnter)
	if !wHdr.OverDirectiveBound || wHdr.Source != "" || wHdr.Header == "" {
		t.Fatalf("over bound header: Over=%v Source=%d Header=%d", wHdr.OverDirectiveBound, len(wHdr.Source), len(wHdr.Header))
	}
	if !rHdr.OK || rHdr.Column != 11 {
		t.Fatalf("over bound header directive: got ok=%v col=%d (%s), want 11", rHdr.OK, rHdr.Column, rHdr.Why)
	}

	// String literal 'bqlang:' in a 4.5 MiB query never copies 4.5 MiB into w.Source.
	litDoc := "SELECT 'bqlang:' AS tag;\n" + strings.Repeat(stmtLine, 450_000)
	var m TextMirror
	m.full("doc", 1, 7, litDoc)
	// Simulate an incremental edit clearing snap so any full-buffer copy would allocate 4.5 MiB.
	m.snap = ""
	start := strings.LastIndexByte(litDoc[:len(litDoc)-1], '\n') + 1
	wLit, why := m.LayoutWindow("doc", 1, 7, start)
	if why != "" {
		t.Fatal(why)
	}
	if wLit.Source != "" || len(wLit.Header) > maxDirectiveHeaderBytes || len(wLit.Text) > formatter.MaxLineLayoutBytes+maxLayoutHead {
		t.Fatalf("4.5 MiB literal window unbounded: source=%d header=%d text=%d", len(wLit.Source), len(wLit.Header), len(wLit.Text))
	}
}

func BenchmarkLayoutWindow4MiBDirective(b *testing.B) {
	doc := "-- bqlang: format.indentation = 4\n" + strings.Repeat("SELECT 1;\n", 420_000) + "SELECT CASE\n"
	var m TextMirror
	m.full("doc", 1, 7, doc)
	start := strings.LastIndexByte(doc, '\n') + 1

	b.ReportAllocs()

	for b.Loop() {
		w, why := m.LayoutWindow("doc", 1, 7, start)
		if why != "" || w.Text == "" {
			b.Fatalf("LayoutWindow: %s", why)
		}
	}
}
