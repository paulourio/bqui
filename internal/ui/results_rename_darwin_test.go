//go:build darwin

package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/objc"
)

// answer is a prompt that records its value and answers text (ok false:
// Cancel).
func answer(text string, ok bool, asked *string) func(string, string, string) (string, bool) {
	return func(_, _, value string) (string, bool) {
		*asked = value

		return text, ok
	}
}

// Rename… on a column title shows the new name in the header and keeps
// the column's name in its tooltip and copies; it is saved under the
// key and shown again by another pane; an empty name brings the column
// name back; Cancel changes nothing.
func TestResultsColumnRename(t *testing.T) {
	run, again := styledRun(t, 5, 6), styledRun(t, 5, 6)
	keeper := app.NewColumnStyles(nil, nil, nil)

	var (
		p, p2   *ResultsPane
		win, w2 objc.ID
	)

	defer onMain(t, func() { objc.Msg(win, "close"); objc.Msg(w2, "close") })

	onMain(t, func() {
		p, win = styledPane(run, keeper)
		p.SetStyleKey("file-1")
	})

	if !pumpUntil(t, func() bool { return p.style.loaded }) {
		t.Fatal("styles never loaded")
	}

	var asked string

	onMain(t, func() {
		if !slices.Contains(p.HeaderMenuTitles(colSize), renameColumnTitle) {
			t.Errorf("title menu lacks Rename…: %q", p.HeaderMenuTitles(colSize))
		}

		p.prompt = answer("  Size\n(bytes) ", true, &asked)
		if !p.RunHeaderMenuItem(colSize, renameColumnTitle) {
			t.Fatal("Rename… did not run")
		}

		if asked != "size" {
			t.Errorf("prompt offered %q, want the column name", asked)
		}

		if got := p.Table.ColumnTitle(colKey(colSize)); got != "Size (bytes)" {
			t.Errorf("renamed title %q", got)
		}

		// Cancel keeps the new name; the prompt offers it.
		p.prompt = answer("ignored", false, &asked)
		p.RunHeaderMenuItem(colSize, renameColumnTitle)

		if got := p.Table.ColumnTitle(colKey(colSize)); asked != "Size (bytes)" || got != "Size (bytes)" {
			t.Errorf("after Cancel: offered %q, title %q", asked, got)
		}

		// Copies keep the column's name.
		if text, _, ok := p.CopyText(CopyRowJSONPath, 0, []int{0}); !ok || !strings.Contains(text, `"size"`) {
			t.Errorf("row JSON %q, copied %v", text, ok)
		}

		// A format on the renamed column keeps the name (one style).
		p.RunHeaderMenuItem(colSize, "Format", "Data Size")

		p2, w2 = styledPane(again, keeper)
		p2.SetStyleKey("file-1")
	})

	waitChart(t, "the saved name", func() bool { return p2.Table.ColumnTitle(colKey(colSize)) == "Size (bytes)" })

	onMain(t, func() {
		if st := p2.styleOf(colSize); st.Format.Kind != colstyle.FormatBytes {
			t.Errorf("saved style %+v lost the format", st)
		}

		// An empty name brings the column name back; the format stays.
		p2.RenameColumn("size", " ")

		if got := p2.Table.ColumnTitle(colKey(colSize)); got != "size" {
			t.Errorf("after clearing: %q", got)
		}

		if st := p2.styleOf(colSize); st != (colstyle.Style{Format: colstyle.Format{Kind: colstyle.FormatBytes}}) {
			t.Errorf("after clearing the name: style %+v", st)
		}

		// Another key shows the column names (control).
		p.SetStyleKey("file-2")

		if got := p.Table.ColumnTitle(colKey(colSize)); got != "size" {
			t.Errorf("unstyled key shows %q", got)
		}
	})
}
