package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
)

// A window is titled by its query, with the workbook below. Only a file
// that autosave does not cover (outside the library, or no library)
// carries the edited marker in its title.
func TestWorkspaceDocTitle(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())

	q, ok := w.CurrentQuery()
	if !ok {
		t.Fatal("no library query open")
	}

	want := DocTitle{Title: q.Name, Subtitle: q.Workbook}
	if got := w.DocTitle(); got != want {
		t.Errorf("library query: %+v, want %+v", got, want)
	}

	w.Edited("SELECT 2", 0, 0)

	want.Edited = true
	if got := w.DocTitle(); got != want || !w.Unsaved() {
		t.Errorf("edited library query: %+v (unsaved %v), want %+v", got, w.Unsaved(), want)
	}

	if g, n := w.Heading(); g != q.Workbook || n != q.Name {
		t.Errorf("Heading = %q, %q: want no edited marker", g, n)
	}

	if err := w.OpenDraft(bq.JobRef{Project: "p", Location: "US", JobID: "job_42"}, q.Workbook, "SELECT 42", time.Now()); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 43", 0, 0) // a draft is never Edited (dotted): nothing to save

	draft := DocTitle{Title: "Copy of job_42", Subtitle: q.Workbook, Draft: true}
	if got := w.DocTitle(); got != draft {
		t.Errorf("draft: %+v, want %+v", got, draft)
	}

	// A file saved outside the library saves only with Save, even with a
	// library: it carries the marker until then.
	w.New()

	outside := filepath.Join(t.TempDir(), "outside.sql")
	if err := w.SaveAs(outside, "", "p"); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 3", 0, 0)

	if got := w.DocTitle(); got != (DocTitle{Title: "outside — Edited", Edited: true}) {
		t.Errorf("edited file outside the library: %+v", got)
	}

	tmp := t.TempDir()
	f := openWorkspace(t, filepath.Join(tmp, "bqui.db"), filepath.Join(tmp, "queries"))
	f.Edited("SELECT word FROM shakespeare", 0, 0)

	if got := f.DocTitle(); got != (DocTitle{Title: "Untitled"}) {
		t.Errorf("unlinked text: %+v", got)
	}

	if err := f.SaveAs(filepath.Join(tmp, "queries", "words.sql"), "", "p"); err != nil {
		t.Fatal(err)
	}

	f.Edited("SELECT word, word_count FROM shakespeare", 0, 0)

	linked := DocTitle{Title: "words — Edited", Edited: true}
	if got := f.DocTitle(); got != linked {
		t.Errorf("edited linked file: %+v, want %+v", got, linked)
	}
}
