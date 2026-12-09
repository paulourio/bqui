package app

import (
	"context"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// A finished query records the account that ran its job (the job's
// user_email), which RunUser then names; a failed query after it leaves
// RunUser naming that account.
func TestFinishedRecordsRunUser(t *testing.T) {
	w, _, _ := picksWorkspace(t)
	ctx := context.Background()

	if user, err := w.RunUser(ctx); err != nil || user != "" {
		t.Fatalf("no runs yet: %q, %v", user, err)
	}

	be := &FakeBackend{}
	rn := NewRunner(RunnerOptions{Backend: be, Metadata: be, Jobs: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	w.Finished(wait(t, rn.Start(bq.QueryRequest{SQL: "SELECT 1 AS x"})), "p", w.FileID())
	w.Finished(wait(t, rn.Start(bq.QueryRequest{SQL: "SELEC broken"})), "p", w.FileID())

	var runs []store.Run

	deadline := time.Now().Add(5 * time.Second)
	for len(runs) < 2 && time.Now().Before(deadline) {
		got, _, err := w.FileRuns(ctx, "")
		if err != nil {
			t.Fatal(err)
		}

		runs = got
		time.Sleep(10 * time.Millisecond)
	}

	if len(runs) != 2 || runs[1].User != fakeUser || runs[0].State != "failed" {
		t.Fatalf("recorded runs = %+v", runs)
	}

	if user, err := w.RunUser(ctx); err != nil || user != fakeUser {
		t.Errorf("RunUser = %q, %v; want %q", user, err, fakeUser)
	}
}
