package picker

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

// TestLocalRunsAgreeWithHistory: Telescope and History build local-run
// rows through one helper (app.LocalJobRow), so state: and u: keep the
// same runs in both.
func TestLocalRunsAgreeWithHistory(t *testing.T) {
	dir := t.TempDir()

	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	lib, err := store.OpenLibrary(dir, "synthetic")
	if err != nil {
		t.Fatal(err)
	}

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Flush() })

	now := time.Now()
	runs := []store.Run{
		{JobID: "job-failed", State: "failed", User: "analyst@example.com", Elapsed: time.Second},
		{JobID: "job-cancelled", State: "cancelled", User: "other@example.com", Elapsed: time.Second},
		{JobID: "job-done", State: "done", User: "other@example.com", Elapsed: time.Second},
		{JobID: "job-fetching", State: "fetching", User: "analyst@example.com"},
		{JobID: "job-running", State: "running"},
	}

	for i, r := range runs {
		r.Project, r.Location, r.SQL = "proj-a", "US", "SELECT 1"
		r.Started = now.Add(time.Duration(i-10) * time.Second)
		if rerr := db.RecordRun(t.Context(), r); rerr != nil {
			t.Fatal(rerr)
		}
	}

	stored, err := db.SearchRuns(t.Context(), "", 100)
	if err != nil {
		t.Fatal(err)
	}

	history := app.JobRowsFromRuns(stored)

	updates := make(chan Update, 64)
	session := New(Options{Workspace: w}, func(u Update) { updates <- u })
	t.Cleanup(session.Close)

	for _, c := range []struct {
		prompt string
		want   []string
	}{
		{"state:error", []string{"job-cancelled", "job-failed"}},
		{"state:running", []string{"job-fetching", "job-running"}},
		{"state:done", []string{"job-done"}},
		{"u:analyst@example.com", []string{"job-failed", "job-fetching"}},
		{`u:"this mac"`, []string{"job-cancelled", "job-done", "job-failed", "job-fetching", "job-running"}},
		{"-u:other@example.com job", []string{"job-failed", "job-fetching", "job-running"}},
	} {
		q := app.ParseJobQuery(c.prompt)

		var hist []string
		for i := range history {
			if q.Match(&history[i], now) {
				hist = append(hist, history[i].Ref.JobID)
			}
		}

		slices.Sort(hist)

		tele := hitNames(runPickerSearch(t, session, updates, Request{Mode: All, Sources: Jobs, Prompt: c.prompt}), Jobs)
		slices.Sort(tele)
		tele = slices.Compact(tele)

		if !slices.Equal(hist, c.want) || !slices.Equal(tele, c.want) {
			t.Errorf("%q: History %v, Telescope %v, want %v", c.prompt, hist, tele, c.want)
		}
	}
}
