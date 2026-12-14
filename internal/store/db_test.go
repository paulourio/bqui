package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/fsbound"
)

func openTest(t *testing.T) (*DB, string) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "bqui.db")

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	return db, path
}

func TestTabsPersistAcrossReopen(t *testing.T) {
	ctx := context.Background()
	db, path := openTest(t)

	tabs := []Tab{
		{ID: "b", Position: 1, Title: "Two", SQL: "SELECT 2"},
		{ID: "a", Position: 0, Title: "One", SQL: "SELECT 1", CursorLine: 3, SessionMode: true, SessionID: "s1"},
	}

	for _, tab := range tabs {
		if err := db.SaveTab(ctx, tab); err != nil {
			t.Fatal(err)
		}
	}

	tabs[1].SQL = "SELECT 1 -- edited"
	if err := db.SaveTab(ctx, tabs[1]); err != nil {
		t.Fatal(err)
	}

	if err := db.SetMeta(ctx, "active_tab", "b"); err != nil {
		t.Fatal(err)
	}

	_ = db.Close()

	db2, err := Open(path) // reopen: migrations must be idempotent
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	got, err := db2.Tabs(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 2 || got[0].ID != "a" || got[0].SQL != "SELECT 1 -- edited" || !got[0].SessionMode || got[0].SessionID != "s1" || got[0].CursorLine != 3 {
		t.Fatalf("tabs = %+v", got)
	}

	if v, _ := db2.Meta(ctx, "active_tab"); v != "b" {
		t.Errorf("active tab = %q", v)
	}

	if v, _ := db2.Meta(ctx, "missing"); v != "" {
		t.Errorf("missing meta = %q", v)
	}

	if err := db2.DeleteTab(ctx, "a"); err != nil {
		t.Fatal(err)
	}

	if got, _ := db2.Tabs(ctx); len(got) != 1 {
		t.Errorf("after delete = %+v", got)
	}
}

func TestRunHistoryFullTextSearch(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	base := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)

	runs := []Run{
		{Started: base, Project: "p", JobID: "job_aaa", SQL: "SELECT word FROM shakespeare", State: "done", Rows: 10},
		{Started: base.Add(time.Minute), Project: "p", JobID: "job_bbb", SQL: "SELECT user_id FROM events WHERE day = '2026-11-01'", State: "failed", Error: "boom"},
		{Started: base.Add(2 * time.Minute), Project: "p", JobID: "job_ccc", SQL: "CREATE TABLE d.events_copy AS SELECT * FROM events", State: "done"},
	}

	for _, r := range runs {
		if err := db.RecordRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	all, err := db.SearchRuns(ctx, "", 10)
	if err != nil || len(all) != 3 || all[0].JobID != "job_ccc" {
		t.Fatalf("all = %+v, %v", all, err)
	}

	cases := map[string][]string{
		"events":       {"job_ccc", "job_bbb"},
		"shakes":       {"job_aaa"}, // prefix match
		"job_bbb":      {"job_bbb"},
		"user_id day":  {"job_bbb"},
		`"); DROP --"`: {}, // never FTS syntax
		"nothing-here": {},
	}

	for q, want := range cases {
		got, err := db.SearchRuns(ctx, q, 10)
		if err != nil {
			t.Fatalf("search %q: %v", q, err)
		}

		var ids []string
		for _, r := range got {
			ids = append(ids, r.JobID)
		}

		if strings.Join(ids, ",") != strings.Join(want, ",") {
			t.Errorf("search %q = %v, want %v", q, ids, want)
		}
	}
}

func TestSavedQueriesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	q := SavedQuery{Path: filepath.Join(dir, QueryFileName("Top words!")), Title: "Top words!", Project: "p", Labels: map[string]string{"team": "data"}}

	if filepath.Base(q.Path) != "top-words.sql" {
		t.Fatalf("file name = %s", filepath.Base(q.Path))
	}

	if err := WriteQuery(q, "SELECT 1;\n\n"); err != nil {
		t.Fatal(err)
	}

	b, _ := os.ReadFile(q.Path)
	if !strings.HasPrefix(string(b), "/* bqui\ntitle = \"Top words!\"\n") || !strings.HasSuffix(string(b), "*/\nSELECT 1;\n") {
		t.Fatalf("file =\n%s", b)
	}

	if err := os.WriteFile(filepath.Join(dir, "plain.sql"), []byte("SELECT 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	_ = os.WriteFile(filepath.Join(dir, ".git", "x.sql"), nil, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o600)

	list, err := ListQueries(dir)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	if list[0].Title != "plain" || list[1].Title != "Top words!" || list[1].Labels["team"] != "data" {
		t.Errorf("list = %+v", list)
	}

	got, body, err := ReadQuery(q.Path)
	if err != nil || body != "SELECT 1;\n" || got.Project != "p" {
		t.Errorf("read = %+v %q %v", got, body, err)
	}

	if l, err := ListQueries(filepath.Join(dir, "missing")); err != nil || len(l) != 0 {
		t.Errorf("missing dir = %v %v", l, err)
	}
}

func TestFileRuns(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	base := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)

	for i, f := range []string{"a", "b", "a"} {
		if err := db.RecordRun(ctx, Run{Started: base.Add(time.Duration(i) * time.Minute), Project: "p", SQL: "SELECT " + f, State: "done", FileID: f}); err != nil {
			t.Fatal(err)
		}
	}

	runs, err := db.FileRuns(ctx, "a", "", 10)
	if err != nil || len(runs) != 2 || !runs[0].Started.After(runs[1].Started) || runs[0].FileID != "a" {
		t.Fatalf("runs = %+v %v", runs, err)
	}

	if runs, _ := db.FileRuns(ctx, "zzz", "", 10); len(runs) != 0 {
		t.Errorf("unknown file runs = %d", len(runs))
	}
}

func TestRecentFileRuns(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	since := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC)

	for _, r := range []Run{
		{FileID: "a", JobID: "j_before", Started: since.Add(-time.Millisecond)},
		{FileID: "a", JobID: "j_at", Started: since},
		{FileID: "a", JobID: "", Started: since.Add(time.Minute)}, // no job
		{FileID: "a", JobID: "j_later", Started: since.Add(2 * time.Minute)},
		{FileID: "b", JobID: "j_other", Started: since.Add(3 * time.Minute)},
		{FileID: "a", JobID: "j_last", Started: since.Add(4 * time.Minute)},
	} {
		r.Project, r.State = "p", "done"
		if err := db.RecordRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	ids := func(limit int) []string {
		runs, err := db.RecentFileRuns(ctx, "a", since, limit)
		if err != nil {
			t.Fatal(err)
		}

		var out []string
		for _, r := range runs {
			out = append(out, r.JobID)
		}

		return out
	}

	if got, want := ids(3), []string{"j_last", "j_later", "j_at"}; !slices.Equal(got, want) {
		t.Errorf("limit 3 = %v, want %v", got, want)
	}

	if got, want := ids(2), []string{"j_last", "j_later"}; !slices.Equal(got, want) {
		t.Errorf("limit 2 = %v, want %v", got, want)
	}
}

func TestRunScriptFlag(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	base := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)

	for i, script := range []bool{true, false} {
		r := Run{Started: base.Add(time.Duration(i) * time.Minute), Project: "p", JobID: "j" + strconv.Itoa(i), State: "done", FileID: "a", Script: script}
		if err := db.RecordRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	check := func(name string, runs []Run, err error) {
		t.Helper()

		if err != nil || len(runs) != 2 {
			t.Fatalf("%s = %+v %v", name, runs, err)
		}

		// Newest first: j1 (not a script), then j0 (a script).
		if runs[0].Script || !runs[1].Script {
			t.Errorf("%s script flags = %v %v, want false true", name, runs[0].Script, runs[1].Script)
		}
	}

	runs, err := db.FileRuns(ctx, "a", "", 10)
	check("FileRuns", runs, err)
	runs, err = db.SearchRuns(ctx, "", 10)
	check("SearchRuns", runs, err)
	runs, err = db.RecentFileRuns(ctx, "a", base, 10)
	check("RecentFileRuns", runs, err)
}

func TestFileRunsSearch(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

	for i, r := range []Run{
		{FileID: "a", JobID: "job_aaa", SQL: "SELECT user_id FROM events"},
		{FileID: "a", JobID: "job_bbb", SQL: "SELECT word FROM shakespeare"},
		{FileID: "b", JobID: "job_ccc", SQL: "SELECT * FROM orders"},
	} {
		r.Started, r.Project, r.State = base.Add(time.Duration(i)*time.Minute), "p", "done"
		if err := db.RecordRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range []struct {
		query string
		want  []string
	}{
		{"", []string{"job_bbb", "job_aaa"}},
		{"events", []string{"job_aaa"}},
		{"job_bb", []string{"job_bbb"}},
		{"orders", nil},          // another file's run
		{`") OR (" NEAR *`, nil}, // FTS syntax is quoted, not parsed
	} {
		runs, err := db.FileRuns(ctx, "a", c.query, 10)

		var got []string
		for _, r := range runs {
			got = append(got, r.JobID)
		}

		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("FileRuns(a, %q) = %v %v, want %v", c.query, got, err, c.want)
		}
	}
}

// TestJobFile finds the newest run of a job that came from a file,
// ignoring runs without one and another project's job of the same ID.
func TestJobFile(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	if id, path, err := db.JobFile(ctx, "p", "j1"); err != nil || id != "" || path != "" {
		t.Fatalf("no runs: %q %q, %v", id, path, err)
	}

	start := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	for i, r := range []Run{
		{Project: "p", JobID: "j1", FileID: "old"},
		{Project: "p", JobID: "j1", FileID: "new", FilePath: "/wb/new.sql"},
		{Project: "p", JobID: "j1"},                  // no file: ignored
		{Project: "q", JobID: "j1", FileID: "other"}, // another project
		{Project: "p", JobID: "j2", FileID: "j2file"},
	} {
		r.Started, r.SQL, r.State = start.Add(time.Duration(i)*time.Minute), "SELECT 1", "done"
		if err := db.RecordRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range []struct{ project, job, want, path string }{
		{"p", "j1", "new", "/wb/new.sql"}, {"q", "j1", "other", ""}, {"p", "j2", "j2file", ""}, {"p", "j3", "", ""}, {"r", "j1", "", ""},
	} {
		if id, path, err := db.JobFile(ctx, c.project, c.job); err != nil || id != c.want || path != c.path {
			t.Errorf("JobFile(%s, %s) = %q %q, %v, want %q %q", c.project, c.job, id, path, err, c.want, c.path)
		}
	}

	// The lookup uses the job index, not a scan of all runs.
	var plan string
	if err := db.db.QueryRowContext(ctx, `EXPLAIN QUERY PLAN SELECT file_id FROM runs
		WHERE project = 'p' AND job_id = 'j1' AND file_id != '' ORDER BY id DESC LIMIT 1`).Scan(new(int), new(int), new(int), &plan); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(plan, "runs_job") {
		t.Errorf("query plan %q does not use runs_job", plan)
	}
}

func TestRecordRunCapsTextAndPrunesWithFTSIntegrity(t *testing.T) {
	old := maxStoredRuns
	maxStoredRuns = 5

	t.Cleanup(func() { maxStoredRuns = old })

	ctx := context.Background()
	db, _ := openTest(t)
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	// Cap SQL and error text at MaxRunTextBytes without splitting multi-byte UTF-8.
	longSQL := strings.Repeat("é", MaxRunTextBytes) // 2 bytes per rune -> 512 KiB
	longErr := strings.Repeat("x", MaxRunTextBytes+128)

	if err := db.RecordRun(ctx, Run{
		Started: base,
		Project: "p",
		JobID:   "job_0",
		SQL:     longSQL,
		Error:   longErr,
		State:   "failed",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := db.SearchRuns(ctx, "", 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("got=%d err=%v", len(got), err)
	}

	if len(got[0].SQL) > MaxRunTextBytes || !utf8.ValidString(got[0].SQL) {
		t.Errorf("SQL len=%d validUTF8=%v, want <= %d and valid", len(got[0].SQL), utf8.ValidString(got[0].SQL), MaxRunTextBytes)
	}

	if len(got[0].Error) != MaxRunTextBytes {
		t.Errorf("Error len=%d, want %d", len(got[0].Error), MaxRunTextBytes)
	}

	// Insert 7 more runs (total 8 -> oldest 3 pruned, keeping newest 5).
	for i := 1; i <= 7; i++ {
		if err = db.RecordRun(ctx, Run{
			Started: base.Add(time.Duration(i) * time.Minute),
			Project: "p",
			JobID:   "job_" + strconv.Itoa(i),
			SQL:     "SELECT token_" + strconv.Itoa(i),
			State:   "done",
		}); err != nil {
			t.Fatal(err)
		}
	}

	all, err := db.SearchRuns(ctx, "", 20)
	if err != nil || len(all) != 5 {
		t.Fatalf("after prune: len=%d err=%v, want 5", len(all), err)
	}

	if all[0].JobID != "job_7" || all[4].JobID != "job_3" {
		t.Errorf("retained range = %s..%s, want job_7..job_3", all[0].JobID, all[4].JobID)
	}

	// Pruned runs must no longer match FTS5 (runs_ad trigger fired).
	if stale, err := db.SearchRuns(ctx, "token_1", 10); err != nil || len(stale) != 0 {
		t.Errorf("pruned run still in FTS: len=%d err=%v", len(stale), err)
	}

	// Retained runs still match FTS5.
	if kept, err := db.SearchRuns(ctx, "token_7", 10); err != nil || len(kept) != 1 || kept[0].JobID != "job_7" {
		t.Errorf("retained run missing in FTS: %+v err=%v", kept, err)
	}

	// FTS5 integrity check must succeed after deletes.
	if _, err := db.db.ExecContext(ctx, `INSERT INTO runs_fts(runs_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("runs_fts integrity-check failed after prune: %v", err)
	}
}

// SetRunJob gives the entry RecordRunID returned its late job: that entry
// only, even beside one with the same start and SQL, and adds none.
func TestSetRunJobUpdatesTheEntry(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	a, err := db.RecordRunID(ctx, Run{Started: started, Project: "billing", SQL: "SELECT 1", State: "cancelled", FileID: "fileA"})
	if err != nil {
		t.Fatal(err)
	}

	b, err := db.RecordRunID(ctx, Run{Started: started, Project: "billing", SQL: "SELECT 1", State: "failed", FileID: "fileB"})
	if err != nil {
		t.Fatal(err)
	}

	if err := db.SetRunJob(ctx, a, Run{JobID: "job_of_A", Location: "US", Project: "proj"}); err != nil {
		t.Fatal(err)
	}

	jobOf := func(file string) Run {
		t.Helper()

		runs, err := db.FileRuns(ctx, file, "", 10)
		if err != nil || len(runs) != 1 {
			t.Fatalf("runs of %s: %+v, %v", file, runs, err)
		}

		return runs[0]
	}

	if ra, rb := jobOf("fileA"), jobOf("fileB"); ra.JobID != "job_of_A" || ra.State != "cancelled" ||
		ra.Location != "US" || ra.Project != "proj" || rb.JobID != "" {
		t.Fatalf("after A's late job: A %+v, B %+v", ra, rb)
	}

	if err := db.SetRunJob(ctx, b, Run{JobID: "job_of_B"}); err != nil {
		t.Fatal(err)
	}

	if ra, rb := jobOf("fileA"), jobOf("fileB"); ra.JobID != "job_of_A" || rb.JobID != "job_of_B" {
		t.Fatalf("after B's late job: A %q, B %q", ra.JobID, rb.JobID)
	}

	// An entry with a job keeps it; a missing entry is no error.
	if err := db.SetRunJob(ctx, a, Run{JobID: "job_other"}); err != nil {
		t.Fatal(err)
	}

	if err := db.SetRunJob(ctx, b+100, Run{JobID: "job_none"}); err != nil {
		t.Fatal(err)
	}

	if ra := jobOf("fileA"); ra.JobID != "job_of_A" {
		t.Errorf("a second late job replaced the first: %q", ra.JobID)
	}

	if found, _ := db.SearchRuns(ctx, "job_of_B", 10); len(found) != 1 {
		t.Errorf("search by job_of_B = %+v", found)
	}

	if _, err := db.db.ExecContext(ctx, `INSERT INTO runs_fts(runs_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("runs_fts integrity-check: %v", err)
	}
}

func TestDBOpenSpecialCharsAndPickerBusyTimeout(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "q?100%20#hash")
	dbPath := filepath.Join(dir, "bqui.db")

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(%q): %v", dbPath, err)
	}
	defer func() { _ = db.Close() }()

	if _, serr := os.Stat(dbPath); serr != nil {
		t.Fatalf("expected db file at %q: %v", dbPath, serr)
	}

	reader, err := db.OpenPickerReader(t.Context())
	if err != nil {
		t.Fatalf("OpenPickerReader: %v", err)
	}
	defer func() { _ = reader.Close() }()

	var timeoutMS int
	if err := reader.db.QueryRowContext(t.Context(), `PRAGMA busy_timeout`).Scan(&timeoutMS); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if timeoutMS != 5000 {
		t.Errorf("picker busy_timeout = %d, want 5000", timeoutMS)
	}
}

// openAtOnce opens path from n goroutines at the same moment, as n bqui
// processes starting together would, and returns their errors.
func openAtOnce(path string, n int) []error {
	var wg sync.WaitGroup

	errs := make([]error, n)
	start := make(chan struct{})

	for i := range n {
		wg.Go(func() {
			<-start

			d, err := Open(path)
			errs[i] = err

			if d != nil {
				_ = d.Close()
			}
		})
	}

	close(start)
	wg.Wait()

	return errs
}

// TestOpenConcurrentMigrations opens one database from several handles
// at once: on a fresh file, and one schema step behind (an upgrade).
// Each step is applied once and no Open fails. The sequential reopen in
// TestTabsPersistAcrossReopen is the control.
func TestOpenConcurrentMigrations(t *testing.T) {
	ctx := context.Background()

	for trial := range 10 {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("fresh%d.db", trial))
		for _, err := range openAtOnce(path, 4) {
			if err != nil {
				t.Fatalf("fresh trial %d: %v", trial, err)
			}
		}

		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}

		var version int
		if err := db.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != len(schema) {
			t.Errorf("fresh trial %d: version %d (%v), want %d", trial, version, err, len(schema))
		}

		_ = db.Close()
	}

	full := schema

	t.Cleanup(func() { schema = full })

	for trial := range 10 {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("behind%d.db", trial))

		schema = full[:len(full)-1]

		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}

		_ = db.Close()
		schema = full

		for _, err := range openAtOnce(path, 4) {
			if err != nil {
				t.Fatalf("one step behind, trial %d: %v", trial, err)
			}
		}

		db, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}

		var n int
		if err := db.db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('tabs') WHERE name = 'file_hash'`).Scan(&n); err != nil || n != 1 {
			t.Errorf("one step behind, trial %d: tabs.file_hash columns = %d (%v)", trial, n, err)
		}

		_ = db.Close()
	}
}

// TestOpenCurrentWhileAnotherWrites opens a database whose schema is
// current while another process holds the write lock: Open only reads,
// so it neither waits for the lock nor fails. Opening a fresh database
// (TestOpenConcurrentMigrations) is the control that takes the lock.
func TestOpenCurrentWhileAnotherWrites(t *testing.T) {
	_, path := openTest(t)

	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = other.Close() })

	ctx := context.Background()

	conn, err := other.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer conn.Close()

	if _, err = conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}

	defer func() { _, _ = conn.ExecContext(ctx, `ROLLBACK`) }()

	start := time.Now()

	d, err := Open(path)
	if err != nil || time.Since(start) > time.Second {
		t.Errorf("Open beside a writer took %v: %v", time.Since(start), err)
	}

	if d != nil {
		_ = d.Close()
	}
}

// TestTwoHandlesWriteWithoutBusy writes from two handles on one file,
// as two bqui processes do. Writes that read first (FileIdentity,
// AddSnapshot, SaveViewStates) wait for the other writer instead of
// failing with SQLITE_BUSY. RecordUsage, which writes first, is the
// control.
func TestTwoHandlesWriteWithoutBusy(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "shared.db")

	var handles [2]*DB

	for i := range handles {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = db.Close() })

		handles[i] = db
	}

	dir := t.TempDir()
	writes := []struct {
		name string
		fn   func(db *DB, worker, iter int) error
	}{
		{"FileIdentity", func(db *DB, worker, iter int) error {
			_, err := db.FileIdentity(ctx, filepath.Join(dir, fmt.Sprintf("q-%d-%d.sql", worker, iter)))

			return err
		}},
		{"AddSnapshot", func(db *DB, worker, iter int) error {
			_, err := db.AddSnapshot(ctx, fmt.Sprintf("fid-%d", iter%3), "q.sql", fmt.Sprintf("SELECT %d, %d", worker, iter), time.Now(), DefaultSnapshotLimits)

			return err
		}},
		{"SaveViewStates", func(db *DB, worker, iter int) error {
			return db.SaveViewStates(ctx, map[ViewKey]string{{fmt.Sprintf("w%d", worker), fmt.Sprintf("f%d", iter)}: "{}"}, 50)
		}},
		{"RecordUsage", func(db *DB, worker, iter int) error {
			_, err := db.RecordUsage(ctx, time.Now(), time.UTC, fmt.Sprintf("p:US.j-%d-%d", worker, iter), 100, 200)

			return err
		}},
	}

	for _, w := range writes {
		var (
			wg    sync.WaitGroup
			mu    sync.Mutex
			fails []error
		)

		start := make(chan struct{})

		for worker, db := range handles {
			wg.Go(func() {
				<-start

				for iter := range 40 {
					if err := w.fn(db, worker, iter); err != nil {
						mu.Lock()
						fails = append(fails, err)
						mu.Unlock()
					}
				}
			})
		}

		close(start)
		wg.Wait()

		if len(fails) > 0 {
			t.Errorf("%s: %d failures, first: %v", w.name, len(fails), fails[0])
		}
	}
}

// TestTabTextLimit crosses the tab text bound: a stored text over
// MaxQueryBytes (written by an older bqui) reads back empty and marked
// dropped, and SaveTab refuses one. Text at exactly the limit is the
// control.
func TestTabTextLimit(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	at := strings.Repeat("A", MaxQueryBytes)
	if _, err := db.db.ExecContext(ctx, `INSERT INTO tabs (id, position, title, sql, file, updated) VALUES ('over', 0, 'Over', ?, '', 0), ('at', 1, 'At', ?, '', 0)`, at+"B", at); err != nil {
		t.Fatal(err)
	}

	if tab, ok, err := db.Tab(ctx, "over"); err != nil || !ok || tab.SQL != "" || !tab.SQLDropped || tab.Title != "Over" {
		t.Errorf("over the limit: ok %v, %d bytes, dropped %v, %v", ok, len(tab.SQL), tab.SQLDropped, err)
	}

	if tab, ok, err := db.Tab(ctx, "at"); err != nil || !ok || len(tab.SQL) != MaxQueryBytes || tab.SQLDropped {
		t.Errorf("at the limit: ok %v, %d bytes, dropped %v, %v", ok, len(tab.SQL), tab.SQLDropped, err)
	}

	if tabs, err := db.Tabs(ctx); err != nil || len(tabs) != 2 || tabs[0].SQL != "" || !tabs[0].SQLDropped || len(tabs[1].SQL) != MaxQueryBytes {
		t.Errorf("Tabs: %d tabs, %v", len(tabs), err)
	}

	if id, err := db.FirstTabID(ctx); err != nil || id != "over" {
		t.Errorf("FirstTabID = %q, %v", id, err)
	}

	for _, id := range []string{"", "missing"} {
		if _, ok, err := db.Tab(ctx, id); ok || err != nil {
			t.Errorf("Tab(%q) = %v, %v; want none", id, ok, err)
		}
	}

	if err := db.SaveTab(ctx, Tab{ID: "big", SQL: at + "B"}); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Errorf("SaveTab over the limit = %v, want ErrTooLarge", err)
	}

	if err := db.SaveTab(ctx, Tab{ID: "big", SQL: at}); err != nil {
		t.Errorf("SaveTab at the limit = %v", err)
	}
}

// TestTabFileStateMigrates opens a database written before the tabs
// table kept file_dirty and file_hash: its rows read as clean with an
// unknown hash, and both round-trip once saved.
func TestTabFileStateMigrates(t *testing.T) {
	ctx := context.Background()
	full := schema

	t.Cleanup(func() { schema = full })

	path := filepath.Join(t.TempDir(), "old.db")
	schema = full[:len(full)-2]

	old, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = old.db.ExecContext(ctx, `INSERT INTO tabs (id, position, title, sql, file, updated) VALUES ('main', 0, 'q', 'SELECT 1', '/x/q.sql', 0)`); err != nil {
		t.Fatal(err)
	}

	_ = old.Close()
	schema = full

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	defer db.Close()

	if tab, ok, terr := db.Tab(ctx, "main"); terr != nil || !ok || tab.SQL != "SELECT 1" || tab.FileDirty || tab.FileHash != "" {
		t.Fatalf("migrated row = %+v, %v, %v", tab, ok, terr)
	}

	want := Tab{ID: "main", SQL: "SELECT 2", File: "/x/q.sql", FileDirty: true, FileHash: "abc"}
	if err = db.SaveTab(ctx, want); err != nil {
		t.Fatal(err)
	}

	if tab, _, _ := db.Tab(ctx, "main"); !tab.FileDirty || tab.FileHash != "abc" {
		t.Errorf("saved row = %+v", tab)
	}
}

// saveOldTab writes a tab row with the columns every schema version has,
// for migration tests that start from an older schema than SaveTab's.
func saveOldTab(ctx context.Context, d *DB, id, title, sql string) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO tabs (id, position, title, sql, file, updated) VALUES (?, 0, ?, ?, '', 0)`, id, title, sql)

	return err
}

// Open creates the database at a path with '#' in a folder name: the
// SQLite URI would otherwise cut the path there and lose its pragmas.
func TestOpenPathWithHash(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "folder#1")
	dbPath := filepath.Join(dir, "bqui.db")

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(%q): %v", dbPath, err)
	}
	defer func() { _ = db.Close() }()

	if _, serr := os.Stat(dbPath); serr != nil {
		parentEntries, _ := os.ReadDir(parent)

		var pnames []string
		for _, e := range parentEntries {
			pnames = append(pnames, e.Name())
		}

		t.Errorf("Open(%q) did not create bqui.db (%v); the parent folder holds %v", dbPath, serr, pnames)
	}
}
