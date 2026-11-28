//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
	"weak"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

// runRefs holds weak references to a finished run and its grid, so the
// test can observe whether the Shell still retains them.
type runRefs struct {
	run  weak.Pointer[app.Run]
	grid weak.Pointer[results.Grid]
}

// live reports whether the run or its grid is still reachable.
func (r runRefs) live() bool { return r.run.Value() != nil || r.grid.Value() != nil }

// newReleaseShell builds a Shell over the fake backend.
func newReleaseShell(t *testing.T) *Shell {
	t.Helper()

	fake := &app.FakeBackend{}

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          fake,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	return s
}

// waitDone waits until r finished and its final update reached the main
// thread.
func waitDone(t *testing.T, r *app.Run) {
	t.Helper()

	select {
	case <-r.Done():
	case <-time.After(30 * time.Second):
		t.Fatalf("run %q did not finish", r.Snapshot().SQL)
	}

	// The final OnUpdate is posted before Done closes; drain it.
	onMain(t, func() {})
}

// runToEnd runs sql in the Shell, waits until the run finished and its
// final update reached the main thread, and returns weak references only.
func runToEnd(t *testing.T, s *Shell, sql string) runRefs {
	t.Helper()

	var r *app.Run

	onMain(t, func() {
		s.RunSQL(sql)
		r = s.Results.Current()
	})

	if r == nil {
		t.Fatalf("RunSQL(%q) started no run", sql)
	}

	waitDone(t, r)

	return runRefs{run: weak.Make(r), grid: weak.Make(r.Snapshot().Grid)}
}

// stillLive GCs until no ref is live or 5 s pass, and returns the indexes
// of the refs still reachable.
func stillLive(t *testing.T, refs ...runRefs) []int {
	t.Helper()

	var live []int

	for deadline := time.Now().Add(5 * time.Second); ; {
		runtime.GC()
		onMain(t, func() {})

		live = live[:0]

		for i, ref := range refs {
			if ref.live() {
				live = append(live, i)
			}
		}

		if len(live) == 0 || time.Now().After(deadline) {
			return slices.Clone(live)
		}

		time.Sleep(50 * time.Millisecond)
	}
}

// TestShellReleasesFinishedRuns checks that the Shell drops every run but
// the one on screen: each old run holds its grid and decoded rows.
func TestShellReleasesFinishedRuns(t *testing.T) {
	s := newReleaseShell(t)

	sqls := []string{
		"SELEC broken", // fails: the results banner explains the error
		"SELECT order_id FROM orders LIMIT 100",
		"SELECT order_id FROM orders LIMIT 101",
		"SELECT order_id FROM orders LIMIT 102",
	}

	refs := make([]runRefs, len(sqls))
	for i, sql := range sqls {
		refs[i] = runToEnd(t, s, sql)
	}

	last := len(refs) - 1

	if live := stillLive(t, refs[:last]...); len(live) > 0 {
		t.Errorf("finished runs still reachable (indexes): %v", live)
	}

	if refs[last].run.Value() == nil {
		t.Error("the run on screen was released")
	}

	runtime.KeepAlive(s)
}

// TestResultsPaneResetReleasesRun checks that Reset (the inspector
// preview, on selecting something that is not a table) drops the run and
// its grid: the pane's snapshot used to keep both.
func TestResultsPaneResetReleasesRun(t *testing.T) {
	s := newReleaseShell(t)
	pp := s.Inspector.PreviewPane()

	refs := showToEnd(t, pp, s.Runner.Start)
	if refs.grid.Value() == nil {
		t.Fatal("the preview run has no grid")
	}

	// Fill the cell memo as a draw would: it must not keep the grid.
	onMain(t, func() { pp.src.CellText(0, colPrefix+"0") })
	onMain(t, pp.Reset)

	if live := stillLive(t, refs); len(live) > 0 {
		t.Errorf("reset pane still reaches the run (run %v, grid %v)",
			refs.run.Value() != nil, refs.grid.Value() != nil)
	}

	runtime.KeepAlive(s)
}

// showToEnd shows a 100-row run in p, waits for it, and returns weak
// references only.
func showToEnd(t *testing.T, p *ResultsPane, start func(bq.QueryRequest) *app.Run) runRefs {
	t.Helper()

	var r *app.Run

	onMain(t, func() {
		r = start(bq.QueryRequest{SQL: "SELECT order_id FROM orders LIMIT 100", Project: "bqui-test"})
		p.Show(r)
	})

	waitDone(t, r)

	return runRefs{run: weak.Make(r), grid: weak.Make(r.Snapshot().Grid)}
}

// TestResultsPaneShowReleasesDrawnGrid checks that a run without a grid
// (a failure here) does not leave the previous grid reachable through
// the cell memo of the last drawn line.
func TestResultsPaneShowReleasesDrawnGrid(t *testing.T) {
	s := newReleaseShell(t)

	first := runToEnd(t, s, "SELECT order_id FROM orders LIMIT 100")
	if first.grid.Value() == nil {
		t.Fatal("the first run has no grid")
	}

	onMain(t, func() { s.Results.src.CellText(0, colPrefix+"0") })

	if failed := runToEnd(t, s, "SELEC broken"); failed.grid.Value() != nil {
		t.Fatal("the failed run has a grid")
	}

	if live := stillLive(t, first); len(live) > 0 {
		t.Errorf("first run still reachable (run %v, grid %v)",
			first.run.Value() != nil, first.grid.Value() != nil)
	}

	runtime.KeepAlive(s)
}

// TestShellReleasesEndSessionRunFromFile checks that an end-session run
// typed in a query file leaves the file map: the map used to be cleared
// after the end-session early return, keeping the run and its grid.
func TestShellReleasesEndSessionRunFromFile(t *testing.T) {
	s := newReleaseShell(t)

	path := filepath.Join(t.TempDir(), "q.sql")
	if err := os.WriteFile(path, []byte(app.EndSessionSQL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		if _, err := s.Workspace.Open(path); err != nil {
			t.Fatal(err)
		}
	})

	end := runToEnd(t, s, app.EndSessionSQL)
	if end.grid.Value() == nil {
		t.Fatal("the end-session run has no grid")
	}

	// Move the screen to another run so only the map could hold it.
	runToEnd(t, s, "SELECT order_id FROM orders LIMIT 100")

	var files int

	onMain(t, func() { files = len(s.runFiles) })

	if files != 0 {
		t.Errorf("runFiles keeps %d finished runs", files)
	}

	if live := stillLive(t, end); len(live) > 0 {
		t.Errorf("end-session run still reachable (run %v, grid %v)",
			end.run.Value() != nil, end.grid.Value() != nil)
	}

	runtime.KeepAlive(s)
}

// TestGridSourceForgetClearsCapacity checks that forget also clears cells
// past the memo's length: after a LineCells error the memo is empty but
// its backing array still holds the previous line's values.
func TestGridSourceForgetClearsCapacity(t *testing.T) {
	s := &gridSource{}
	ref := s.memoLeftover()

	s.forget()

	for deadline := time.Now().Add(2 * time.Second); ref.Value() != nil && time.Now().Before(deadline); {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}

	if ref.Value() != nil {
		t.Error("forget kept a value past the memo's length")
	}

	runtime.KeepAlive(s)
}

// memoLeftover leaves one value in the memo's backing array, past its
// length, as a failed LineCells does, and returns a weak reference to it.
func (s *gridSource) memoLeftover() weak.Pointer[[256]byte] {
	v := new([256]byte)
	s.memoCells = []results.Cell{{Kind: results.Value, V: v}}[:0]

	return weak.Make(v)
}
