package app

import (
	"context"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
)

// Load Rows adds no row to the Runs history: a CTAS run and its Load Rows
// run record one row. The control, a query run after them, records its
// own.
func TestLoadRowsRecordsNoRun(t *testing.T) {
	w, _, db := picksWorkspace(t)
	ctx := context.Background()

	be := &FakeBackend{}
	rn := NewRunner(RunnerOptions{Backend: be, Metadata: be, Jobs: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	ctas := rn.Start(bq.QueryRequest{SQL: "CREATE TABLE `bqui-demo.analytics.history_2026` AS SELECT 1 AS x"})
	w.Finished(wait(t, ctas), "p", w.FileID())

	loaded := wait(t, rn.LoadCreatedRows(ctas))
	if loaded.Grid == nil || !loaded.LoadsRows {
		t.Fatalf("Load Rows: grid %v, marked %v (%v)", loaded.Grid != nil, loaded.LoadsRows, loaded.Err)
	}

	w.Finished(loaded, "p", w.FileID())
	w.Finished(wait(t, rn.Start(bq.QueryRequest{SQL: "SELECT 1 AS x"})), "p", w.FileID())

	count := func() int {
		runs, err := db.FileRuns(ctx, w.FileID(), "", 10)
		if err != nil {
			t.Fatal(err)
		}

		return len(runs)
	}

	// Recording is asynchronous: wait for the two rows, then give a third
	// the time to land.
	deadline := time.Now().Add(5 * time.Second)
	for count() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	time.Sleep(300 * time.Millisecond)

	if n := count(); n != 2 {
		t.Errorf("%d history rows for a CTAS, its Load Rows and a query, want 2", n)
	}
}
