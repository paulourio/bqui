//go:build darwin

package ui

import (
	"slices"
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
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

func TestLineIndent(t *testing.T) {
	doc := "SELECT 1;\n  SELECT id\n  FROM t;\nx; SELECT 2"

	cases := []struct {
		o    app.RunOrigin
		want string
	}{
		{app.RunOrigin{Line: 1, Character: 2}, "  "},
		{app.RunOrigin{Line: 0, Character: 0}, ""},
		{app.RunOrigin{Line: 3, Character: 3}, ""}, // after other text
		{app.RunOrigin{Line: 9, Character: 0}, ""},
	}

	for _, c := range cases {
		if got := lineIndent(doc, c.o); got != c.want {
			t.Errorf("%+v: %q, want %q", c.o, got, c.want)
		}
	}
}

// TestRunTexts: the texts a sort edit may meet are newest first, keep the
// run's SQL last, hold each text once and stay within maxRunTexts.
func TestRunTexts(t *testing.T) {
	er := &editorRun{sql: "q"}

	if got := runTexts(er); !slices.Equal(got, []string{"q"}) {
		t.Errorf("fresh run %q", got)
	}

	noteRunText(er, "a", "q", nil)
	noteRunText(er, "b", "a", nil)
	noteRunText(er, "a", "q", nil) // an undo back to a, then the same edit again

	if got := runTexts(er); !slices.Equal(got, []string{"a", "b", "q"}) {
		t.Errorf("after a, b, a: %q", got)
	}

	for i := range 20 {
		noteRunText(er, strconv.Itoa(i), "q", nil)
	}

	if got := runTexts(er); len(got) != maxRunTexts || got[0] != "19" || got[len(got)-1] != "q" {
		t.Errorf("bounded: %q", got)
	}
}

// TestSortEditJobsMode: under sort-jobs a sort on this Mac leaves the
// query alone and a sort job edits it.
func TestSortEditJobsMode(t *testing.T) {
	s, _, _ := newSortShell(t)

	onMain(t, func() {
		p := s.Results
		col := p.cols[p.ColumnIndex("order_id")]

		s.sortEdits.mode = app.SortEditsJobs
		s.editorRun = &editorRun{id: p.Current().Snapshot().ID, doc: s.Workspace.DocKey(), placed: true, sql: "SELECT order_id FROM t"}

		s.editQueryForSort(col, true, false)

		if s.sortEdits.busy {
			t.Error("a sort on this Mac started an edit under sort-jobs")
		}

		s.editQueryForSort(col, true, true)

		if !s.sortEdits.busy {
			t.Error("a sort job did not start an edit under sort-jobs")
		}
	})

	// Let the edit end (the planner posts back) before the Shell goes.
	pumpUntil(t, func() bool { return !s.sortEdits.busy })
	onMain(t, func() { s.editorRun, s.sortEdits.mode = nil, app.SortEditsAlways })
}

// TestSortEditPreservedAcrossQuerySwitch: parking a query's results when
// switching to another query and returning keeps its editorRun so sorting
// still edits the query.
func TestSortEditPreservedAcrossQuerySwitch(t *testing.T) {
	s, q, other := newSortShell(t)

	var (
		qDoc  string
		runID int
	)

	onMain(t, func() {
		qDoc = s.Workspace.DocKey()
		runID = s.Results.Current().Snapshot().ID
		s.editorRun = &editorRun{
			id:     runID,
			doc:    qDoc,
			sql:    sortShellSQL,
			placed: true,
		}

		s.OpenLibraryQuery(other.Path)
		if s.editorRun != nil {
			t.Error("switching away kept the outgoing editorRun")
		}

		s.OpenLibraryQuery(q.Path)
		if s.editorRun == nil || s.editorRun.id != runID || s.editorRun.doc != qDoc || !s.editorRun.placed {
			t.Fatalf("returning to query 1 lost editorRun: %+v", s.editorRun)
		}

		if !s.editorRun.cleared {
			t.Error("returned editorRun should mark Monaco run mark cleared")
		}
	})
}

// TestSortEditRestoredPastRun: reopening a query's own past run binds
// editorRun once its SQL matches the open document, and leaves it nil when
// the open document holds different SQL.
func TestSortEditRestoredPastRun(t *testing.T) {
	s, _, _ := newSortShell(t)

	var (
		jobRef bq.JobRef
		fileID string
		qDoc   string
	)

	onMain(t, func() {
		snap := s.Results.Current().Snapshot()
		if snap.Job == nil {
			t.Fatal("initial run has no job ref")
		}

		jobRef = *snap.Job
		fileID = s.Workspace.FileID()
		qDoc = s.Workspace.DocKey()
		s.clearEditorRun()
		s.openPastJob(jobRef, fileID)
	})

	if !pumpUntil(t, func() bool {
		return s.editorRun != nil && s.editorRun.placed && s.editorRun.doc == qDoc && s.editorRun.sql == sortShellSQL
	}) {
		t.Fatalf("openPastJob did not bind matching editorRun: %+v", s.editorRun)
	}

	// Control: when the open query has different text, openPastJob leaves
	// editorRun nil.
	onMain(t, func() {
		s.Workspace.EditedDoc(qDoc, new("SELECT 999"), 0, 0)
		s.clearEditorRun()
		s.openPastJob(jobRef, fileID)
	})

	if !pumpUntil(t, func() bool {
		c := s.Results.Current()

		return c != nil && c.Snapshot().State == app.RunDone
	}) {
		t.Fatal("past job did not finish")
	}

	for range 10 {
		onMain(t, func() {})
	}

	onMain(t, func() {
		if s.editorRun != nil {
			t.Errorf("mismatched open query bound editorRun: %+v", s.editorRun)
		}

		s.Workspace.EditedDoc(qDoc, new(sortShellSQL), 0, 0)
	})
}

// TestSortEditProbeToLocal: a sort requested while the tier is TierProbe
// still triggers OnSortEdit once continueSort resolves it to TierLocal.
func TestSortEditProbeToLocal(t *testing.T) {
	p := queryPane(t, "SELECT v, s FROM t")

	var edits []bool

	onMain(t, func() {
		p.OnSortEdit = func(_ results.Column, desc, _ bool) { edits = append(edits, desc) }
		p.snap.More = true
		p.snap.TotalRows = 0
		p.snap.ResultTable = &bq.TableRef{Project: "p", Dataset: "d", Table: "t"}

		// Simulate a sort requested while TierProbe (waiting, editSent=false),
		// then rows finish loading locally.
		p.sort.want, p.sort.waiting, p.sort.editSent = results.SortBy(0, true), true, false
		p.snap.More = false
		p.continueSort()
	})

	if !pumpUntil(t, func() bool { k, w := p.SortState(); return k == results.SortBy(0, true) && !w }) {
		t.Fatal("local sort did not finish")
	}

	if len(edits) != 1 || !edits[0] {
		t.Fatalf("OnSortEdit calls = %v, want [true]", edits)
	}
}
