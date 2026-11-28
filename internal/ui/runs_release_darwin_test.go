//go:build darwin

package ui

import (
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

// runRefs holds weak references to a finished run and its grid, so the
// test can observe whether the Shell still retains them.
type runRefs struct {
	run  weak.Pointer[app.Run]
	grid weak.Pointer[results.Grid]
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

	select {
	case <-r.Done():
	case <-time.After(30 * time.Second):
		t.Fatalf("run %q did not finish", sql)
	}

	// The final OnUpdate is posted before Done closes; drain it.
	onMain(t, func() {})

	return runRefs{run: weak.Make(r), grid: weak.Make(r.Snapshot().Grid)}
}

// TestShellReleasesFinishedRuns checks that the Shell drops every run but
// the one on screen: each old run holds its grid and decoded rows.
func TestShellReleasesFinishedRuns(t *testing.T) {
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

	var live []int

	for deadline := time.Now().Add(5 * time.Second); ; {
		runtime.GC()
		onMain(t, func() {})

		live = live[:0]

		for i, ref := range refs[:last] {
			if ref.run.Value() != nil || ref.grid.Value() != nil {
				live = append(live, i)
			}
		}

		if len(live) == 0 || time.Now().After(deadline) {
			break
		}

		time.Sleep(50 * time.Millisecond)
	}

	if len(live) > 0 {
		t.Errorf("finished runs still reachable (indexes): %v", live)
	}

	if refs[last].run.Value() == nil {
		t.Error("the run on screen was released")
	}

	runtime.KeepAlive(s)
}
