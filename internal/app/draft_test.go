package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

// libraryFiles lists the library's .sql files, relative to its root.
func libraryFiles(t *testing.T, lib *store.Library) []string {
	t.Helper()

	var out []string

	err := filepath.WalkDir(lib.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !d.IsDir() && strings.HasSuffix(path, ".sql") {
			rel, _ := filepath.Rel(lib.Root, path)
			out = append(out, rel)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	slices.Sort(out)

	return out
}

var draftJob = bq.JobRef{Project: "p", Location: "US", JobID: "job_42"}

// A draft writes nothing until its text changes; then it becomes a query
// with the same document key, cursor and path, and autosaves like one.
func TestDraftBecomesAQueryOnItsFirstEdit(t *testing.T) {
	dir := t.TempDir()
	w, db := openLibraryWorkspace(t, dir)
	lib := w.Library()

	mine, _ := w.CurrentQuery()
	w.Edited("SELECT 'edited'", 0, 0)

	if err := w.OpenDraft(draftJob, mine.Workbook, "SELECT 42", time.Now()); err != nil {
		t.Fatal(err)
	}

	// The open query was saved on the way.
	if _, body, _ := store.ReadQuery(mine.Path); strings.TrimSpace(body) != "SELECT 'edited'" {
		t.Fatalf("query not saved before the draft: %q", body)
	}

	d, ok := w.Draft()
	if !ok || d.Job != draftJob || d.Workbook != mine.Workbook || d.Placeholder || d.Name != "Copy of job_42" || d.ID == "" {
		t.Fatalf("Draft = %+v, %v", d, ok)
	}

	if w.DocKey() != d.ID || w.DocPath() != filepath.Join(lib.Root, mine.Workbook, "Copy of job_42.sql") {
		t.Fatalf("draft key %q path %q", w.DocKey(), w.DocPath())
	}

	before := libraryFiles(t, lib)

	// Null control: the same text (a trailing newline aside), cursor moves
	// and flushes write nothing and keep the draft.
	w.Edited("SELECT 42\n", 0, 3)
	w.Moved(0, 5)

	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	if w.DraftChanged() || w.Dirty() || w.Unsaved() {
		t.Fatalf("untouched draft changed=%v dirty=%v unsaved=%v", w.DraftChanged(), w.Dirty(), w.Unsaved())
	}

	if got := libraryFiles(t, lib); !slices.Equal(got, before) {
		t.Fatalf("an untouched draft wrote files: %v, was %v", got, before)
	}

	// Relaunch restores the query shown before the draft.
	w2, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	if w2.Tab().File != mine.Path {
		t.Fatalf("relaunch = %+v, want %s", w2.Tab(), mine.Path)
	}

	// The first change of the text is the edit that keeps it.
	w.Edited("SELECT 43", 0, 9)

	if !w.DraftChanged() {
		t.Fatal("edited draft not changed")
	}

	q, err := w.Materialize("", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	if q.Name != "Copy of job_42" || q.Workbook != mine.Workbook || q.Path != d.Path {
		t.Fatalf("query = %+v, want the draft's %+v", q, d)
	}

	meta, body, err := store.ReadQuery(q.Path)
	if err != nil || strings.TrimSpace(body) != "SELECT 43" || meta.ID != "" {
		t.Fatalf("file = %+v %q %v (expected plain headerless SQL)", meta, body, err)
	}

	tab := w.Tab()
	if _, ok := w.Draft(); ok || tab.File != q.Path || tab.CursorCol != 9 || w.DocKey() != d.ID || w.FileID() != d.ID || w.Dirty() {
		t.Fatalf("after Materialize: tab %+v key %q", tab, w.DocKey())
	}

	if cur, ok := w.CurrentQuery(); !ok || cur.Path != q.Path {
		t.Fatalf("CurrentQuery = %+v %v", cur, ok)
	}

	// From here it is an ordinary query: edits autosave.
	w.Edited("SELECT 44", 0, 0)

	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	if _, body, _ := store.ReadQuery(q.Path); strings.TrimSpace(body) != "SELECT 44" {
		t.Fatalf("not autosaved: %q", body)
	}

	if w.TakeDroppedDraft() != "" {
		t.Fatal("a kept draft reported as dropped")
	}
}

// Leaving an untouched draft drops it, once named for the window's note;
// DiscardDraft drops it quietly and names the query to show again.
func TestDraftDroppedWhenLeft(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	lib := w.Library()
	mine, _ := w.CurrentQuery()
	before := libraryFiles(t, lib)

	if err := w.OpenDraft(draftJob, mine.Workbook, "SELECT 42", time.Now()); err != nil {
		t.Fatal(err)
	}

	if _, err := w.Switch(mine.Path); err != nil {
		t.Fatal(err)
	}

	if got := w.TakeDroppedDraft(); got != "Copy of job_42" {
		t.Fatalf("dropped = %q", got)
	}

	if got := w.TakeDroppedDraft(); got != "" {
		t.Fatalf("dropped named twice: %q", got)
	}

	// A second Open Job replaces the first draft.
	if err := w.OpenDraft(draftJob, mine.Workbook, "SELECT 42", time.Now()); err != nil {
		t.Fatal(err)
	}

	if err := w.OpenDraft(bq.JobRef{Project: "p", JobID: "job_43"}, mine.Workbook, "SELECT 43", time.Now()); err != nil {
		t.Fatal(err)
	}

	if got := w.TakeDroppedDraft(); got != "Copy of job_42" {
		t.Fatalf("replaced draft dropped = %q", got)
	}

	if prev := w.DiscardDraft(); prev != mine.Path {
		t.Fatalf("DiscardDraft = %q, want %q", prev, mine.Path)
	}

	if _, ok := w.Draft(); ok || w.TakeDroppedDraft() != "" {
		t.Fatal("DiscardDraft left the draft or named it")
	}

	if got := libraryFiles(t, lib); !slices.Equal(got, before) {
		t.Fatalf("dropped drafts wrote files: %v, was %v", got, before)
	}
}

// A taken name gets -2 when the draft opens, and -3 when -2 is taken by
// the time the draft becomes a query. Without a workbook the draft sits
// in a placeholder, created only with the query; one created meanwhile
// (a new window) is used as it is.
func TestDraftNamesAndPlaceholderWorkbook(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	lib := w.Library()
	mine, _ := w.CurrentQuery()
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	if _, err := lib.CreateNamedQuery(mine.Workbook, "Copy of job_42", "SELECT 0"); err != nil {
		t.Fatal(err)
	}

	if err := w.OpenDraft(draftJob, mine.Workbook, "SELECT 42", now); err != nil {
		t.Fatal(err)
	}

	if d, _ := w.Draft(); d.Name != "Copy of job_42-2" {
		t.Fatalf("name = %q, want -2", d.Name)
	}

	if _, err := lib.CreateNamedQuery(mine.Workbook, "Copy of job_42-2", "SELECT 0"); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 43", 0, 0)

	q, err := w.Materialize("", now)
	if err != nil || q.Name != "Copy of job_42-2-2" {
		t.Fatalf("Materialize = %+v %v", q, err)
	}

	// Placeholder: nothing on disk until the query is created.
	before := libraryFiles(t, lib)
	wbs, _, _ := lib.Workbooks()

	if err = w.OpenDraft(draftJob, "", "SELECT 42", now); err != nil {
		t.Fatal(err)
	}

	d, _ := w.Draft()
	if !d.Placeholder || d.Workbook != lib.FreeWorkbookName(now) || lib.WorkbookExists(d.Workbook) {
		t.Fatalf("placeholder draft = %+v", d)
	}

	if got := libraryFiles(t, lib); !slices.Equal(got, before) {
		t.Fatalf("placeholder wrote files: %v", got)
	}

	if got, _, _ := lib.Workbooks(); len(got) != len(wbs) {
		t.Fatalf("placeholder created a workbook: %v", got)
	}

	// A new window needs the workbook: it is created once, and the draft
	// then sits in it.
	if err = w.EnsureDraftWorkbook(now); err != nil {
		t.Fatal(err)
	}

	if err = w.EnsureDraftWorkbook(now); err != nil {
		t.Fatal(err)
	}

	d2, _ := w.Draft()
	if d2.Placeholder || d2.Workbook != d.Workbook || !lib.WorkbookExists(d.Workbook) || d2.ID != d.ID {
		t.Fatalf("after EnsureDraftWorkbook = %+v", d2)
	}

	if got, _, _ := lib.Workbooks(); len(got) != len(wbs)+1 {
		t.Fatalf("workbooks = %v, want one more", got)
	}

	w.Edited("SELECT 1 + 1", 0, 0)

	if q, err = w.Materialize("Renamed", now); err != nil || q.Workbook != d.Workbook || q.Name != "Renamed" {
		t.Fatalf("Materialize into the workbook = %+v %v", q, err)
	}

	if got, _, _ := lib.Workbooks(); len(got) != len(wbs)+1 {
		t.Fatalf("workbooks = %v, want no second one", got)
	}

	// Without the new window, the placeholder is created with the query.
	if err = w.OpenDraft(bq.JobRef{Project: "p", JobID: "job_9"}, "gone", "SELECT 9", now); err != nil {
		t.Fatal(err)
	}

	if q, err = w.Materialize("", now); err != nil || q.Workbook != "gone" || !lib.WorkbookExists("gone") {
		t.Fatalf("Materialize with a placeholder = %+v %v", q, err)
	}
}

// A failed create keeps the draft and its text; the next try succeeds.
func TestDraftMaterializeFailureKeepsTheDraft(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into read-only folders")
	}

	w, _ := openLibraryWorkspace(t, t.TempDir())
	mine, _ := w.CurrentQuery()
	wbDir := filepath.Join(w.Library().Root, mine.Workbook)

	if err := w.OpenDraft(draftJob, mine.Workbook, "SELECT 42", time.Now()); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 43", 0, 0)

	if err := os.Chmod(wbDir, 0o500); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(wbDir, 0o700) })

	if _, err := w.Materialize("", time.Now()); err == nil {
		t.Fatal("Materialize into a read-only workbook succeeded")
	}

	if d, ok := w.Draft(); !ok || w.Tab().SQL != "SELECT 43" || w.DocKey() != d.ID {
		t.Fatalf("draft lost after a failed create: %+v", w.Tab())
	}

	if err := os.Chmod(wbDir, 0o700); err != nil {
		t.Fatal(err)
	}

	if q, err := w.Materialize("", time.Now()); err != nil || w.Tab().File != q.Path {
		t.Fatalf("retry = %+v %v", q, err)
	}
}

// Bounds: blank SQL and SQL over the new-query limit open nothing; SQL at
// the limit opens and becomes a query that can be opened again. Without a
// library nothing opens.
func TestDraftBounds(t *testing.T) {
	noLib, err := OpenWorkspace(WorkspaceOptions{Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	if err = noLib.OpenDraft(draftJob, "wb", "SELECT 1", time.Now()); err == nil {
		t.Fatal("OpenDraft without a library succeeded")
	}

	if _, err = noLib.Materialize("", time.Now()); !errors.Is(err, ErrNoDraft) {
		t.Fatalf("Materialize without a draft = %v", err)
	}

	w, _ := openLibraryWorkspace(t, t.TempDir())
	mine, _ := w.CurrentQuery()

	if err = w.OpenDraft(draftJob, mine.Workbook, "  \n", time.Now()); !errors.Is(err, ErrNoSQL) {
		t.Fatalf("blank SQL = %v", err)
	}

	over := strings.Repeat("a", store.MaxNewQueryTextBytes+1)
	if err = w.OpenDraft(draftJob, mine.Workbook, over, time.Now()); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("oversized SQL = %v, want ErrTooLarge", err)
	}

	if _, ok := w.Draft(); ok || w.Tab().File != mine.Path {
		t.Fatalf("a refused draft replaced the query: %+v", w.Tab())
	}

	at := strings.Repeat("a", store.MaxNewQueryTextBytes)
	if err = w.OpenDraft(draftJob, mine.Workbook, at, time.Now()); err != nil {
		t.Fatal(err)
	}

	q, err := w.Materialize("", time.Now())
	if err != nil {
		t.Fatalf("at-limit Materialize: %v", err)
	}

	if _, err = w.Switch(mine.Path); err != nil {
		t.Fatal(err)
	}

	if _, err = w.Switch(q.Path); err != nil {
		t.Fatalf("the at-limit query does not open: %v", err)
	}
}

func TestCopyOfName(t *testing.T) {
	for in, want := range map[string]string{
		"job_abc":             "Copy of job_abc",
		"domain.com:proj.job": "Copy of domain.com-proj.job",
		"a/b\x00c":            "Copy of a-b-c",
		"":                    "Copy of job",
		"  ":                  "Copy of job",
	} {
		got := CopyOfName(in)
		if got != want || store.ValidName(got) != nil {
			t.Errorf("CopyOfName(%q) = %q (valid %v), want %q", in, got, store.ValidName(got), want)
		}
	}
}
