//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/results"
)

// TestSortEditQueueBound: a sort waiting for a pending query edit belongs
// to its run. When another run (another query's) takes its place before
// the pending edit ends, the waiting sort edits nothing; Server Order
// drops it.
func TestSortEditQueueBound(t *testing.T) {
	s, _, _ := newSortShell(t)

	onMain(t, func() {
		p := s.Results
		id := p.cols[p.ColumnIndex("order_id")]
		cur := p.Current().Snapshot().ID

		s.sortEdits.mode = "always"
		s.editorRun = &editorRun{id: cur, doc: s.Workspace.DocKey(), placed: true, sql: "SELECT a FROM t1"}

		// An edit is pending; this sort waits for it.
		s.sortEdits.busy = true
		s.editQueryForSort(id, true, false)

		if s.sortEdits.next == nil {
			t.Fatal("the sort did not wait for the pending edit")
		}

		// Run 2, of other SQL, is now the editor's run and the shown one.
		s.editorRun = &editorRun{id: cur, doc: s.Workspace.DocKey(), placed: true, sql: "SELECT x FROM t2"}
		s.sortEditDone()

		if s.sortEdits.busy {
			t.Error("run 1's waiting sort started an edit of run 2's query")
		}

		// Server Order drops a waiting sort.
		s.sortEdits.busy = true
		s.editQueryForSort(id, false, false)
		p.requestSort(results.ServerOrder)

		if s.sortEdits.next != nil {
			t.Error("Server Order kept the waiting sort")
		}

		s.sortEdits.busy, s.editorRun = false, nil
	})
}
