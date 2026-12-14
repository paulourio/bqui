package app

import (
	"os"
	"path/filepath"
	"strings"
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

// A query's default title follows the rule of where its file lives: a
// query the library holds is named by the library's query extensions (as
// the tree names it), any other file by filepath.Ext. Save As with an
// empty title then writes no title into the header, inside the library
// or out, and Open titles an outside file by filepath.Ext. The control is
// a .sql library, where both rules agree.
func TestSaveAsDefaultTitleFollowsQueryExts(t *testing.T) {
	for _, c := range []struct {
		ext, outsideTitle string
		exts              []string
	}{
		{".bq.sql", "x.bq", []string{".bq.sql"}},
		{".sql", "x", nil},
	} {
		t.Run(c.ext, func(t *testing.T) {
			w, _ := openLibraryWorkspace(t, t.TempDir())
			lib := w.Library()

			if c.exts != nil {
				if _, err := lib.SetQueryExts(c.exts); err != nil {
					t.Fatal(err)
				}
			}

			noTitle := func(path string) {
				t.Helper()

				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}

				if strings.Contains(string(raw), "title") {
					t.Errorf("Save As %s froze a title into the header:\n%s", filepath.Base(path), raw)
				}
			}

			in := filepath.Join(lib.Root, "report"+c.ext)
			if err := w.SaveAs(in, "", "p"); err != nil {
				t.Fatal(err)
			}

			noTitle(in)

			outDir := t.TempDir()

			out := filepath.Join(outDir, "x"+c.ext)
			if err := os.WriteFile(out, []byte("SELECT 2\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			if _, err := w.Open(out); err != nil {
				t.Fatal(err)
			}

			if got := w.Tab().Title; got != c.outsideTitle {
				t.Errorf("outside file opened with title %q, want %q", got, c.outsideTitle)
			}

			out2 := filepath.Join(outDir, "y"+c.ext)
			if err := w.SaveAs(out2, "", "p"); err != nil {
				t.Fatal(err)
			}

			noTitle(out2)
		})
	}
}
