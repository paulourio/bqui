//go:build darwin

package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// jsonPaneOf shows g in a JSON pane without a window (main thread); its
// copy messages go to notes.
func jsonPaneOf(g *results.Grid, notes *[]string) *JSONPane {
	p := newJSONPane(nil, nil, nil, nil)
	keepView(p.View)
	p.notifyHook = func(m string) { *notes = append(*notes, m) }
	p.Update(app.RunSnapshot{Grid: g})

	return p
}

// ndjsonRows is the NDJSON copy of rows 0..n-1 of g under lim.
func ndjsonRows(g *results.Grid, n int64, lim results.CopyLimits) app.CopyResult {
	return app.BuildCopy(context.Background(), app.CopyRequest{
		Kind: app.CopyNDJSON, Grid: g, Lines: rowLines(g, gridLines(n)), Limits: lim,
	})
}

// TestJSONCopyAllOffMain checks Copy All over 200k rows returns at once
// and the pasteboard then holds the first 100,000 rows, with the message.
func TestJSONCopyAllOffMain(t *testing.T) {
	g := memGrid(t, 200_000, "n")
	want := ndjsonRows(g, 200_000, results.CopyLimits{})

	if strings.Count(want.Text, "\n") != app.MaxCopyLines || !strings.Contains(want.Msg, "100,000 rows") {
		t.Fatalf("expected copy: %d rows, %q", strings.Count(want.Text, "\n"), want.Msg)
	}

	var (
		notes []string
		took  time.Duration
	)

	clearPasteboard(t)
	onMain(t, func() {
		p := jsonPaneOf(g, &notes)

		start := time.Now()
		p.RunMenuItem("Copy All as NDJSON", -1)
		took = time.Since(start)
	})

	if took > 50*time.Millisecond {
		t.Errorf("Copy All took %v on the main thread, want under 50 ms", took)
	}

	waitMain(t, "the copy", func() bool { return !copyBusy() })
	onMain(t, func() {
		if got := appkit.PasteboardString(); got != want.Text {
			t.Errorf("pasted %d bytes, want %d", len(got), len(want.Text))
		}

		if len(notes) == 0 || notes[len(notes)-1] != want.Msg {
			t.Errorf("notes %q, want %q", notes, want.Msg)
		}
	})
}

// TestJSONCopyStopsBeforeLimit checks Copy All and ⌘C stop before the row
// that crosses the byte limit, not after it (the old Copy All overshot by
// a row), and copy everything at the limit (control).
func TestJSONCopyStopsBeforeLimit(t *testing.T) {
	t.Cleanup(func() { SetCopyLimits(results.CopyLimits{}) })

	g := memGrid(t, 10, "n")
	three, four := ndjsonRows(g, 3, results.CopyLimits{}).Text, ndjsonRows(g, 4, results.CopyLimits{}).Text

	for _, how := range []string{"Copy All", "⌘C"} {
		for _, c := range []struct {
			rows  int64
			limit int
			want  string
			cut   bool
		}{{10, len(four) - 1, three, true}, {4, len(four), four, false}} {
			var notes []string

			SetCopyLimits(results.CopyLimits{Bytes: c.limit})
			clearPasteboard(t)
			onMain(t, func() {
				p := jsonPaneOf(g, &notes)
				if how == "Copy All" {
					p.rows = c.rows // only the first rows are loaded
					p.RunMenuItem("Copy All as NDJSON", -1)
				} else {
					p.Table.SelectRows(0, int(c.rows)-1)
					objc.Msg(p.Table.View, "copy:", objc.Nil)
				}
			})
			waitMain(t, "the copy", func() bool { return !copyBusy() })
			onMain(t, func() {
				got := appkit.PasteboardString()
				cut := len(notes) == 1 && strings.Contains(notes[0], "Copied the first 3 rows") && strings.Contains(notes[0], "Export")

				if got != c.want || cut != c.cut || !c.cut && len(notes) != 0 {
					t.Errorf("%s, limit %d: pasted %d bytes (want %d), notes %q", how, c.limit, len(got), len(c.want), notes)
				}
			})
		}
	}
}

// TestJSONCopyRowForms checks the JSON tab's row copies equal the
// results grid's for the same row.
func TestJSONCopyRowForms(t *testing.T) {
	g := memGrid(t, 10, "n")

	for _, c := range []struct {
		title string
		kind  app.CopyKind
	}{{"Copy Row as JSON", app.CopyRowJSON}, {"Copy Row as Indented JSON", app.CopyRowIndented}} {
		line, _ := g.FirstLine(5)
		want := app.BuildCopy(context.Background(), app.CopyRequest{Kind: c.kind, Grid: g, Line: line, Cols: results.DefaultColumns}).Text

		var notes []string

		clearPasteboard(t)
		onMain(t, func() { jsonPaneOf(g, &notes).RunMenuItem(c.title, 5) })
		waitMain(t, c.title, func() bool { return appkit.PasteboardString() == want })
	}
}
