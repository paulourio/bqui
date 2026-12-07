//go:build darwin

package ui

import (
	"context"
	"testing"

	"github.com/paulourio/bqlang/lsp"
)

// Two statements on one line: the lineage focus picks the box at the
// statement's line and column, not the first box on the line (review
// N3). A column between them matches neither box; a line with one box
// takes it whatever the column.
func TestLineageFocusLineAndColumn(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.ShowBottomTab(TabLineage) })

	a := "CREATE TEMP TABLE a AS SELECT 1 AS x;"
	b := "SELECT x FROM a;"
	stmts := []lsp.StatementInfo{
		{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}}, Kind: lsp.StatementKindOther, Text: a},
		{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: len(a) + 1}}, Kind: lsp.StatementKindOther, Text: b},
		{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 0}}, Kind: lsp.StatementKindOther, Text: "SELECT 2 AS y;"},
	}

	onMain(t, func() { s.lineage.publish() })

	res := s.lineage.pipe.Run(context.Background(), stmts)
	if res == nil || res.Err != nil {
		t.Fatalf("no lineage result: %+v", res)
	}

	onMain(t, func() { s.lineage.apply(res) })

	cases := []struct {
		at   lineFocus
		want int
	}{
		{lineFocus{line: 1, col: 1}, 1},
		{lineFocus{line: 1, col: len(a) + 2}, 2}, // the second statement on line 1
		{lineFocus{line: 1, col: 10}, 0},         // inside the first: no box starts there
		{lineFocus{line: 2, col: 5}, 3},          // the only box on line 2
	}

	for _, c := range cases {
		onMain(t, func() {
			s.lineage.focusLine(c.at, true)

			if got := s.Lineage().SelectedStatement(); got != c.want {
				t.Errorf("focus at %d:%d selects statement %d, want %d", c.at.line, c.at.col, got, c.want)
			}
		})
	}
}
