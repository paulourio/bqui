package app

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func waitPicks(t *testing.T, c *ChartPicks) {
	t.Helper()

	if !c.Wait(5 * time.Second) {
		t.Fatal("chart picks writes did not finish")
	}
}

func loadData(t *testing.T, c *ChartPicks, fileID string) (string, bool) {
	t.Helper()

	data, ok, err := c.Load(context.Background(), fileID)
	if err != nil {
		t.Fatal(err)
	}

	return string(data), ok
}

func picksWorkspace(t *testing.T) (*Workspace, *ChartPicks, *store.DB) {
	t.Helper()

	w, db := openLibraryWorkspace(t, t.TempDir())

	c := w.ChartPicks()
	if c == nil {
		t.Fatal("no chart picks writer")
	}

	return w, c, db
}

// TestChartPicksSaveLoad saves the open query's picks in its sidecar.
func TestChartPicksSaveLoad(t *testing.T) {
	w, c, _ := picksWorkspace(t)
	id, path := w.FileID(), w.Tab().File

	if _, ok := loadData(t, c, id); ok {
		t.Fatal("picks before a save")
	}

	if err := c.Save(id, "", []byte(`{"x":"day"}`)); err != nil {
		t.Fatal(err)
	}

	waitPicks(t, c)

	if got, ok := loadData(t, c, id); !ok || got != `{"x":"day"}` {
		t.Fatalf("loaded %q, %v", got, ok)
	}

	if sc, _, err := store.ReadSidecar(path); err != nil || string(sc.Chart) != `{"x":"day"}` {
		t.Fatalf("sidecar = %s, %v", sc.Chart, err)
	}

	c.Forget(id)
	waitPicks(t, c)

	if _, ok := loadData(t, c, id); ok {
		t.Fatal("picks after Forget")
	}

	if _, exists, _ := store.ReadSidecar(path); exists {
		t.Fatal("an empty sidecar left its file")
	}
}

func TestChartPicksSizeCap(t *testing.T) {
	w, c, _ := picksWorkspace(t)
	id := w.FileID()

	if err := c.Save(id, "", bytes.Repeat([]byte("a"), store.MaxChartPicksBytes+1)); !errors.Is(err, store.ErrChartPicksTooLarge) {
		t.Fatalf("over the cap: %v", err)
	}

	if _, ok := loadData(t, c, id); ok {
		t.Fatal("an oversize save was kept")
	}

	at := []byte(`"` + string(bytes.Repeat([]byte("a"), store.MaxChartPicksBytes-2)) + `"`)
	if err := c.Save(id, "", at); err != nil {
		t.Fatalf("at the cap: %v", err)
	}

	waitPicks(t, c)

	if sc, _, err := store.ReadSidecar(w.Tab().File); err != nil || len(sc.Chart) != store.MaxChartPicksBytes {
		t.Fatalf("sidecar holds %d bytes, %v", len(sc.Chart), err)
	}
}

// TestChartPicksForJob finds a job's query as History does in a later
// session (nothing bound): by the path its run recorded, when the file
// there still has the run's ID.
func TestChartPicksForJob(t *testing.T) {
	w, c, db := picksWorkspace(t)
	ctx := context.Background()
	id, path := w.FileID(), w.Tab().File

	run := store.Run{Started: time.Now(), Project: "p", JobID: "j", SQL: "SELECT 1", State: "done", FileID: id, FilePath: path}
	if err := db.RecordRun(ctx, run); err != nil {
		t.Fatal(err)
	}

	_ = c.Save(id, "", []byte(`{"v":1}`))
	waitPicks(t, c)

	later := NewChartPicks(db, NewSidecars(db, quietLog()), quietLog())

	if got, data, ok, err := later.ForJob(ctx, "p", "j"); err != nil || got != id || !ok || string(data) != `{"v":1}` {
		t.Fatalf("History: %q, %q, %v, %v", got, data, ok, err)
	}

	if got, _, ok, err := later.ForJob(ctx, "p", "unknown"); err != nil || got != "" || ok {
		t.Fatalf("unknown job: %q, %v, %v", got, ok, err)
	}

	// The path now holds another query: not bound there.
	run.JobID, run.FileID = "j2", "another"
	if err := db.RecordRun(ctx, run); err != nil {
		t.Fatal(err)
	}

	again := NewChartPicks(db, NewSidecars(db, quietLog()), quietLog())

	if got, _, ok, err := again.ForJob(ctx, "p", "j2"); err != nil || got != "another" || ok {
		t.Fatalf("another file at the path: %q, %v, %v", got, ok, err)
	}
}

// TestRunsRecordFilePath: a finished run records the query file's path.
func TestRunsRecordFilePath(t *testing.T) {
	w, _, db := picksWorkspace(t)
	ctx := context.Background()

	job := bq.JobRef{Project: "p", Location: "US", JobID: "job_1"}
	snap := RunSnapshot{Kind: RunKindQuery, SQL: "SELECT 1", Started: time.Now(), Job: &job}
	w.Finished(snap, "p", w.FileID())

	deadline := time.Now().Add(5 * time.Second)

	for {
		id, path, err := db.JobFile(ctx, job.Project, job.JobID)
		if err == nil && id == w.FileID() && path == w.Tab().File {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("job file = %q %q, %v", id, path, err)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

func TestChartPicksNil(t *testing.T) {
	if NewChartPicks(nil, nil, nil) != nil {
		t.Fatal("a writer without sidecars")
	}

	var c *ChartPicks

	if err := c.Save("f", "", []byte("{}")); err != nil {
		t.Fatal(err)
	}

	if data, ok, err := c.Load(context.Background(), "f"); data != nil || ok || err != nil {
		t.Fatal("nil writer loaded picks")
	}

	if _, _, ok, err := c.ForJob(context.Background(), "p", "j"); ok || err != nil {
		t.Fatal("nil writer found a job")
	}

	c.Forget("f")
	c.Touch("f", "")
	c.Reset()

	if !c.Wait(time.Millisecond) {
		t.Fatal("nil writer waits")
	}
}

func TestWorkspaceSharesSidecars(t *testing.T) {
	w, c, _ := picksWorkspace(t)

	sib, err := w.Sibling("second", "")
	if err != nil {
		t.Fatal(err)
	}

	if sib.ChartPicks() != c || sib.Sidecars() != w.Sidecars() || w.Sidecars() == nil {
		t.Fatal("a sibling workspace has its own chart picks or sidecars")
	}
}
