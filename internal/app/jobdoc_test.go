package app

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

func TestJobDocIsReadOnlyAndNotPersisted(t *testing.T) {
	tmp := t.TempDir()

	lib, _ := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	open := func() *Workspace {
		w, oerr := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 'mine'", Delay: time.Hour})
		if oerr != nil {
			t.Fatal(oerr)
		}

		return w
	}

	w := open()
	mine, _ := w.CurrentQuery()
	w.Edited("SELECT 'edited'", 0, 0)

	ref := bq.JobRef{Project: "p", Location: "US", JobID: "job_42"}
	if err = w.OpenJobDoc(ref, "SELECT 42"); err != nil {
		t.Fatal(err)
	}

	// The open query was saved on the way; the job doc is read-only.
	if _, body, _ := store.ReadQuery(mine.Path); strings.TrimSpace(body) != "SELECT 'edited'" {
		t.Fatalf("query not saved before job doc: %q", body)
	}

	w.Edited("SELECT 'typed into job'", 0, 0)

	if w.Tab().SQL != "SELECT 42" || w.Dirty() || w.Title() != "Job History / job_42" {
		t.Fatalf("job doc = %+v dirty=%v title=%q", w.Tab(), w.Dirty(), w.Title())
	}

	if got, ok := w.JobDoc(); !ok || got != ref {
		t.Fatalf("JobDoc = %+v %v", got, ok)
	}

	if err = w.Flush(); err != nil {
		t.Fatal(err)
	}

	// Relaunch restores the last real query, not the job document.
	if w2 := open(); w2.Tab().File != mine.Path {
		t.Fatalf("relaunch = %+v", w2.Tab())
	}

	// Save to Workbook makes an editable query with the job's SQL.
	q, err := w.SaveJobDocTo(mine.Workbook)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := w.JobDoc(); ok || !strings.Contains(w.Tab().SQL, "SELECT 42") || w.Tab().File != q.Path {
		t.Fatalf("after save = %+v", w.Tab())
	}

	if _, body, _ := store.ReadQuery(q.Path); !strings.HasPrefix(body, "-- From job job_42\nSELECT 42") {
		t.Errorf("saved body = %q", body)
	}
}

// TestSaveJobDocToNilLibraryAndSizeCap verifies P2-20: SaveJobDocTo returns
// an error instead of panicking when the workspace has no library, and
// rejects job SQL whose prefixed text exceeds store.MaxNewQueryTextBytes
// without leaving an unopenable file behind.
func TestSaveJobDocToNilLibraryAndSizeCap(t *testing.T) {
	// Negative control: nil library returns an error without panicking.
	wNoLib, err := OpenWorkspace(WorkspaceOptions{Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	ref := bq.JobRef{Project: "p", Location: "US", JobID: "job_nil"}
	if err = wNoLib.OpenJobDoc(ref, "SELECT 1"); err != nil {
		t.Fatal(err)
	}

	if _, err = wNoLib.SaveJobDocTo("wb"); err == nil {
		t.Fatal("SaveJobDocTo with nil library succeeded")
	}

	// Size bound: prefix + SQL one byte over MaxNewQueryTextBytes is rejected.
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	w, err := OpenWorkspace(WorkspaceOptions{Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	open, _ := w.CurrentQuery()
	prefix := "-- From job job_big\n"
	bigSQL := strings.Repeat("a", store.MaxNewQueryTextBytes-len(prefix)+1)

	if err = w.OpenJobDoc(bq.JobRef{Project: "p", Location: "US", JobID: "job_big"}, bigSQL); err != nil {
		t.Fatal(err)
	}

	if _, err = w.SaveJobDocTo(open.Workbook); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("oversized SaveJobDocTo err = %v, want ErrTooLarge", err)
	}

	// Exactly at MaxNewQueryTextBytes succeeds and opens cleanly.
	exactSQL := strings.Repeat("a", store.MaxNewQueryTextBytes-len(prefix))
	if err = w.OpenJobDoc(bq.JobRef{Project: "p", Location: "US", JobID: "job_big"}, exactSQL); err != nil {
		t.Fatal(err)
	}

	q, err := w.SaveJobDocTo(open.Workbook)
	if err != nil {
		t.Fatalf("at-limit SaveJobDocTo failed: %v", err)
	}

	if w.Tab().File != q.Path {
		t.Fatalf("open file = %q, want %q", w.Tab().File, q.Path)
	}
}
