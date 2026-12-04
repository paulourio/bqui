//go:build darwin

package ui

import (
	"context"
	"testing"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/dag"
)

// A box toggled while a build runs stays toggled: the result, laid out
// for the request from before the toggle, is laid out again on apply.
func TestLineageToggleDuringBuild(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.ShowBottomTab(TabLineage) })
	applyLineage(t, s, lineageTestSQL) // the first scene, box collapsed

	stmts := []lsp.StatementInfo{
		{Range: lsp.Range{Start: lsp.Position{Line: 0}}, Text: lineageTestSQL[0]},
		{Range: lsp.Range{Start: lsp.Position{Line: 1}}, Text: lineageTestSQL[1]},
	}

	// The fetch starts its build with the current request…
	res := s.lineage.pipe.Run(context.Background(), stmts)
	if res == nil || res.Tab == nil {
		t.Fatal("no result")
	}

	// …the user expands the box and switches direction meanwhile…
	onMain(t, func() {
		p := s.Lineage()
		s.lineage.toggle(p, p.Scene().Key(lineageElem(t, p.Scene(), "2 · SELECT")))
		s.setLineageDir(dag.LeftToRight)
	})

	// …and the stale result is applied: the canvas must still end up
	// expanded and left to right (the default is top to bottom).
	onMain(t, func() { s.lineage.apply(res) })

	waitMain(t, "the relayout for the current view", func() bool {
		p := s.Lineage()
		l := p.Layout()

		return l != nil && p.Scene() == res.Scene && l.Dir == dag.LeftToRight && l.Visible(lineageElem(t, p.Scene(), "daily"))
	})
}
