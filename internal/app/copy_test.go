package app

import (
	"context"
	"encoding/base64"
	"iter"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/results"
)

// memGrid is a finished in-memory grid of rows.
func memGrid(fields []results.Field, rows [][]any) *results.Grid {
	var m results.MemoryStore

	g := results.NewGrid(fields, &m)
	results.AppendRows(g, &m, rows)
	g.Finish(nil)

	return g
}

// idGrid has n one-column rows 0..n-1.
func idGrid(n int) *results.Grid {
	rows := make([][]any, n)
	for i := range rows {
		rows[i] = []any{int64(i)}
	}

	return memGrid([]results.Field{{Name: "id", Type: results.TypeInt64}}, rows)
}

func allLines(n int64) iter.Seq[int64] {
	return func(yield func(int64) bool) {
		for l := range n {
			if !yield(l) {
				return
			}
		}
	}
}

func build(req CopyRequest) CopyResult { return BuildCopy(context.Background(), req) }

func checkMsg(t *testing.T, name, msg string, want ...string) {
	t.Helper()

	for _, w := range want {
		if !strings.Contains(msg, w) {
			t.Errorf("%s: message %q lacks %q", name, msg, w)
		}
	}
}

// TestBuildCopyLineCap crosses the 100,000-line cap for both line kinds,
// with a control at it.
func TestBuildCopyLineCap(t *testing.T) {
	for _, kind := range []CopyKind{CopyTSV, CopyNDJSON} {
		at := build(CopyRequest{Kind: kind, Grid: idGrid(MaxCopyLines), Lines: allLines(MaxCopyLines)})
		if n := strings.Count(at.Text, "\n"); at.Msg != "" || n < MaxCopyLines {
			t.Errorf("kind %d at the cap: %d lines, message %q", kind, n, at.Msg)
		}

		over := build(CopyRequest{Kind: kind, Grid: idGrid(MaxCopyLines + 1), Lines: allLines(MaxCopyLines + 1)})
		if over.Text != at.Text {
			t.Errorf("kind %d over the cap: %d bytes, want the %d at the cap", kind, len(over.Text), len(at.Text))
		}

		unit := map[CopyKind]string{CopyTSV: "lines", CopyNDJSON: "rows"}[kind]
		checkMsg(t, "line cap", over.Msg, "Copied the first 100,000 "+unit, "at most 100,000 "+unit, "Export")
	}
}

// TestBuildCopyByteCap crosses the 32 MiB cap with NDJSON rows (TSV cells
// are cut for display, so a line cannot get that long), and checks the
// TSV wording under a lowered limit.
func TestBuildCopyByteCap(t *testing.T) {
	fields := []results.Field{{Name: "s", Type: results.TypeString}}
	frame := len(results.AppendRowJSON(nil, fields, []any{""})) + 1 // with its newline
	half := MaxCopyBytes / 2

	// Two rows of exactly half the cap each: both fit.
	rows := [][]any{{strings.Repeat("a", half-frame)}, {strings.Repeat("b", half-frame)}, {"c"}}
	g := memGrid(fields, rows)

	at := build(CopyRequest{Kind: CopyNDJSON, Grid: g, Lines: allLines(2)})
	if len(at.Text) != MaxCopyBytes || at.Msg != "" {
		t.Errorf("at the cap: %d bytes, message %q", len(at.Text), at.Msg)
	}

	over := build(CopyRequest{Kind: CopyNDJSON, Grid: g, Lines: allLines(3)})
	if len(over.Text) != MaxCopyBytes {
		t.Errorf("one row over the cap: %d bytes", len(over.Text))
	}

	checkMsg(t, "byte cap", over.Msg, "Copied the first 2 rows", "at most 32 MiB", "Export")

	// A row alone over the cap: nothing, with its size.
	big := memGrid(fields, [][]any{{strings.Repeat("x", MaxCopyBytes)}})

	refused := build(CopyRequest{Kind: CopyNDJSON, Grid: big, Lines: allLines(1)})
	if refused.Text != "" {
		t.Errorf("row over the cap copied %d bytes", len(refused.Text))
	}

	checkMsg(t, "row over the cap", refused.Msg, "Nothing copied", "32.00 MiB", "32 MiB a copy holds", "Export")

	// TSV under a lowered limit names "lines" and the limit.
	tsv := build(CopyRequest{Kind: CopyTSV, Grid: idGrid(10), Lines: allLines(10), Limits: results.CopyLimits{Bytes: 9}})
	if tsv.Text != "id\n0\n1\n2\n" {
		t.Errorf("lowered TSV = %q", tsv.Text)
	}

	checkMsg(t, "lowered TSV", tsv.Msg, "Copied the first 3 lines", "at most 9 B")

	if r := build(CopyRequest{Kind: CopyTSV, Grid: idGrid(10), Lines: allLines(10), Limits: results.CopyLimits{Lines: 4}}); !strings.Contains(r.Msg, "at most 4 lines") {
		t.Errorf("lowered line limit message %q", r.Msg)
	}
}

// TestBuildCopyRowForms checks the row forms through BuildCopy, from a
// grid line and from a row in hand, and the values form's size message.
func TestBuildCopyRowForms(t *testing.T) {
	row := []any{int64(7), []any{"Ana", nil}, []any{"a", "b"}}
	g := memGrid(rowJSONFields, [][]any{row})

	for _, kind := range []CopyKind{CopyRowJSON, CopyRowIndented, CopyRowValues} {
		want, _ := CopyRow(kind, rowJSONFields, row, testCols)

		if got := build(CopyRequest{Kind: kind, Grid: g, Line: 1, Cols: testCols}); got.Text != want || got.Msg != "" {
			t.Errorf("kind %d from line 1: %q, %q", kind, got.Text, got.Msg)
		}

		if got := build(CopyRequest{Kind: kind, Fields: rowJSONFields, Row: row, Cols: testCols}); got.Text != want {
			t.Errorf("kind %d in hand: %q", kind, got.Text)
		}

		lim := results.CopyLimits{Bytes: len(want) - 1}
		refused := build(CopyRequest{Kind: kind, Grid: g, Line: 0, Cols: testCols, Limits: lim})
		checkMsg(t, "row form over the limit", refused.Msg, "Nothing copied", Bytes(int64(len(want))), "Export")

		if refused.Text != "" {
			t.Errorf("kind %d over the limit copied %q", kind, refused.Text)
		}
	}
}

// TestBuildCopyCompactFallback checks a 9 MiB row copied as indented JSON
// comes back compact, with a message naming the layout's bound.
func TestBuildCopyCompactFallback(t *testing.T) {
	fields := []results.Field{{Name: "s", Type: results.TypeString}}
	row := []any{strings.Repeat("x", 9<<20)}

	got := build(CopyRequest{Kind: CopyRowIndented, Fields: fields, Row: row, Cols: testCols})
	if got.Text != string(results.AppendRowJSON(nil, fields, row)) {
		t.Errorf("not the compact row: %d bytes", len(got.Text))
	}

	checkMsg(t, "compact fallback", got.Msg, "Copied as compact JSON", "9.00 MiB", "8 MiB the layout handles")

	// Control: a small row is laid out with no message.
	if small := build(CopyRequest{Kind: CopyRowIndented, Fields: fields, Row: []any{"x"}, Cols: testCols}); small.Msg != "" {
		t.Errorf("small row message %q", small.Msg)
	}
}

// TestBuildCopyCell checks a cell copies its whole value, and a value past
// the limit is refused with its size before it is formatted.
func TestBuildCopyCell(t *testing.T) {
	fields := []results.Field{{Name: "s", Type: results.TypeString}, {Name: "b", Type: results.TypeBytes}}
	long := strings.Repeat("y", 5000) // longer than a grid cell shows
	g := memGrid(fields, [][]any{{long, []byte("abcdef")}})

	if got := build(CopyRequest{Kind: CopyCell, Grid: g, Col: 0}); got.Text != long || got.Msg != "" {
		t.Errorf("string cell: %d bytes, %q", len(got.Text), got.Msg)
	}

	if got := build(CopyRequest{Kind: CopyCell, Grid: g, Col: 1}); got.Text != base64.StdEncoding.EncodeToString([]byte("abcdef")) {
		t.Errorf("bytes cell: %q", got.Text)
	}

	refused := build(CopyRequest{Kind: CopyCell, Grid: g, Col: 0, Limits: results.CopyLimits{Bytes: 4999}})
	checkMsg(t, "string cell over", refused.Msg, "Nothing copied: the value is 4.88 KiB", "Export")

	refused = build(CopyRequest{Kind: CopyCell, Grid: g, Col: 1, Limits: results.CopyLimits{Bytes: 7}})
	checkMsg(t, "bytes cell over", refused.Msg, "the value is 8 B")

	if refused.Text != "" {
		t.Errorf("bytes cell over copied %q", refused.Text)
	}

	if got := build(CopyRequest{Kind: CopyCell, Grid: g, Col: 1, Limits: results.CopyLimits{Bytes: 8}}); got.Text == "" {
		t.Error("bytes cell at the limit: nothing copied")
	}
}

// TestBuildCopyInvalidUTF8 checks text with invalid UTF-8 is repaired, so
// AppKit does not turn it into an empty copy.
func TestBuildCopyInvalidUTF8(t *testing.T) {
	g := memGrid([]results.Field{{Name: "s", Type: results.TypeString}}, [][]any{{"a\xffb"}})

	if got := build(CopyRequest{Kind: CopyCell, Grid: g}); got.Text != "a�b" {
		t.Errorf("cell = %q", got.Text)
	}
}

// TestBuildCopyAllSample checks a Copy All carries its coverage.
func TestBuildCopyAllSample(t *testing.T) {
	cov := Coverage{Loaded: 10, Total: 40, Sample: true}

	got := build(CopyRequest{Kind: CopyNDJSON, Grid: idGrid(10), Lines: allLines(10), All: true, Coverage: cov})
	if got.Sample == nil || *got.Sample != cov {
		t.Errorf("sample = %+v", got.Sample)
	}

	if got := build(CopyRequest{Kind: CopyNDJSON, Grid: idGrid(10), Lines: allLines(10)}); got.Sample != nil {
		t.Errorf("selection copy sample = %+v", got.Sample)
	}
}

func TestSampleNote(t *testing.T) {
	for _, c := range []struct {
		cov  Coverage
		want string
	}{
		{Coverage{Loaded: 10_000, Total: 1_234_567, Sample: true}, "Sample: Copy All copied the first 10,000 of 1,234,567 rows."},
		{Coverage{Loaded: 10_000, Sample: true}, "Sample: Copy All copied the first 10,000 rows; more remain on the server."},
		{Coverage{Loaded: 10_000, Total: 10_000}, ""},
	} {
		if got := SampleNote("Copy All copied", c.cov); got != c.want {
			t.Errorf("%+v: %q, want %q", c.cov, got, c.want)
		}
	}

	if got := SampleNote("results.csv holds", Coverage{Loaded: 5, Total: 9, Sample: true}); got != "Sample: results.csv holds the first 5 of 9 rows." {
		t.Errorf("export note %q", got)
	}
}

// TestValueTooLarge checks the single-value refusal follows MaxCopyBytes.
func TestValueTooLarge(t *testing.T) {
	if msg := ValueTooLarge(MaxCopyBytes); msg != "" {
		t.Errorf("at the cap: %q", msg)
	}

	checkMsg(t, "over the cap", ValueTooLarge(MaxCopyBytes+1), "Nothing copied: the value is 32.00 MiB", "32 MiB a copy holds")
}
