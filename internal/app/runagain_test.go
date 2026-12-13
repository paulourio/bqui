package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

func TestSameRunSQL(t *testing.T) {
	const sql = "SELECT 1\nFROM t"

	for _, c := range []struct {
		text string
		want bool
	}{
		{sql, true},
		{sql + "\n", true},
		{"\n" + sql, true},
		{" \t\n" + sql + "\t \n\n", true},
		{"SELECT 1\n  FROM t", false},    // whitespace inside counts
		{"-- From job x\n" + sql, false}, // comments count
		{"SELECT 1\r\nFROM t", false},    // line endings count
		{"select 1\nfrom t", false},      // case counts
		{"", false},
	} {
		if got := SameRunSQL(c.text, sql); got != c.want {
			t.Errorf("SameRunSQL(%q) = %v, want %v", c.text, got, c.want)
		}
	}

	if SameRunSQL(" \n", "\n") {
		t.Error("blank text matched blank SQL")
	}
}

func TestJobRunSQL(t *testing.T) {
	job := func(sql string) *bigquery.Job {
		return &bigquery.Job{Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: sql}}}
	}

	for _, j := range []*bigquery.Job{nil, {}, {Configuration: &bigquery.JobConfiguration{}}, job("  \n")} {
		if _, err := JobRunSQL(j); !errors.Is(err, ErrNoJobSQL) {
			t.Errorf("JobRunSQL(%+v) err = %v", j, err)
		}
	}

	// Control: exactly at the limit.
	at := strings.Repeat("x", store.MaxNewQueryTextBytes)
	if got, err := JobRunSQL(job(at)); err != nil || len(got) != store.MaxNewQueryTextBytes {
		t.Fatalf("at the limit: %d bytes, %v", len(got), err)
	}

	_, err := JobRunSQL(job(at + "x"))
	if !errors.Is(err, fsbound.ErrTooLarge) || !strings.Contains(err.Error(), "16 MiB") {
		t.Fatalf("over the limit: %v", err)
	}
}

func TestRunAgainWorkbookName(t *testing.T) {
	if got := RunAgainWorkbookName("job_abc"); got != "New run of job_abc" {
		t.Errorf("name = %q", got)
	}

	if got := RunAgainWorkbookName("a/b:c\x00d"); got != "New run of a-b-c-d" {
		t.Errorf("name = %q", got)
	}

	long := RunAgainWorkbookName(strings.Repeat("j", 1024))
	if len(long) > len("New run of ")+maxRunAgainIDBytes {
		t.Errorf("long name is %d bytes", len(long))
	}

	for _, id := range []string{"job_abc", "a/b:c", strings.Repeat("é", 300), "", " .x "} {
		if err := store.ValidName(RunAgainWorkbookName(id)); err != nil {
			t.Errorf("RunAgainWorkbookName(%q) = %q is not a valid name", id, RunAgainWorkbookName(id))
		}
	}
}

func runAgainWorkspace(t *testing.T) (*Workspace, *store.Library) {
	t.Helper()

	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 'open'", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	return w, lib
}

func TestOpenMatches(t *testing.T) {
	w, _ := runAgainWorkspace(t)

	if !w.OpenMatches("SELECT 'open'") || !w.OpenMatches("\nSELECT 'open'\n\n") {
		t.Fatal("open text not matched")
	}

	if w.OpenMatches("SELECT 'other'") {
		t.Fatal("other text matched")
	}

	// A draft matches: running it creates its query.
	if err := w.OpenDraft(bq.JobRef{Project: "p", Location: "US", JobID: "job_x"}, "", "SELECT 'draft'", time.Now()); err != nil {
		t.Fatal(err)
	}

	if !w.OpenMatches("SELECT 'draft'") || w.OpenMatches("SELECT 'open'") {
		t.Fatal("a draft must match its own text only")
	}
}

func TestFindQueryWithSQLAndNewRunQuery(t *testing.T) {
	ctx := context.Background()
	w, lib := runAgainWorkspace(t)
	open, _ := w.CurrentQuery()

	// The open query is skipped even though its file matches.
	res, err := w.FindQueryWithSQL(ctx, "SELECT 'open'", store.DefaultFindLimits)
	if err != nil || res.Found {
		t.Fatalf("open query found on disk: %+v %v", res, err)
	}

	other, err := lib.CreateQuery(open.Workbook, "SELECT 'open'")
	if err != nil {
		t.Fatal(err)
	}

	if res, err = w.FindQueryWithSQL(ctx, "  SELECT 'open'\n", store.DefaultFindLimits); err != nil || !res.Found || res.Query.Path != other.Path {
		t.Fatalf("second query not found: %+v %v", res, err)
	}

	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

	q, err := w.NewRunQuery("job_x", "SELECT 'new'", now)
	if err != nil || q.Workbook != "New run of job_x" || q.Name != "Untitled-1" {
		t.Fatalf("new run query = %+v %v", q, err)
	}

	if _, body, _ := store.ReadQuery(q.Path); body != "SELECT 'new'\n" {
		t.Errorf("body = %q", body)
	}

	if cur, ok := w.CurrentQuery(); !ok || cur.Path != q.Path || w.FileID() == "" {
		t.Errorf("open = %+v %v, file ID %q", cur, ok, w.FileID())
	}

	if q2, err := w.NewRunQuery("job_x", "SELECT 'new'", now); err != nil || q2.Workbook != "New run of job_x-2" {
		t.Errorf("second new run query = %+v %v", q2, err)
	}
}

// TestNewRunQueryLimitAndRollback verifies P2-20: SQL over
// MaxNewQueryTextBytes fails before leaving a workbook behind, and a Switch
// failure removes both the newly created query file and its workbook.
func TestNewRunQueryLimitAndRollback(t *testing.T) {
	w, lib := runAgainWorkspace(t)
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

	// Over MaxNewQueryTextBytes: fails cleanly without creating a workbook.
	if _, err := w.NewRunQuery("job_big", strings.Repeat("x", store.MaxNewQueryTextBytes+1), now); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("oversized NewRunQuery err = %v, want ErrTooLarge", err)
	}

	if _, err := os.Stat(filepath.Join(lib.Root, RunAgainWorkbookName("job_big"))); !os.IsNotExist(err) {
		t.Fatalf("oversized NewRunQuery left workbook behind: %v", err)
	}

	// Switch failure: make the currently open query dirty and turn its
	// file into a folder, so the autosave inside w.Switch fails, forcing
	// rollback. (A read-only folder no longer works: its queries save
	// only with Save, so Switch does not write them.)
	open, ok := w.CurrentQuery()
	if !ok {
		t.Fatal("expected an open query")
	}

	w.Edited("SELECT 'dirty'", 0, 0)

	if err := os.Remove(open.Path); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(open.Path, 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := w.NewRunQuery("job_fail", "SELECT 1", now); err == nil {
		t.Fatal("expected Switch failure when open query cannot be saved")
	}

	if _, err := os.Stat(filepath.Join(lib.Root, RunAgainWorkbookName("job_fail"))); !os.IsNotExist(err) {
		t.Fatalf("failed Switch left workbook behind: %v", err)
	}
}
