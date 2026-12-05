package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

func TestQueryText(t *testing.T) {
	tmp := t.TempDir()

	lib, lerr := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if lerr != nil {
		t.Fatal(lerr)
	}

	w, werr := OpenWorkspace(WorkspaceOptions{Library: lib, InitialSQL: "SELECT 'saved'", Delay: time.Hour})
	if werr != nil {
		t.Fatal(werr)
	}

	open, ok := w.CurrentQuery()
	if !ok {
		t.Fatal("no open query")
	}

	if err := w.Save(); err != nil {
		t.Fatal(err)
	}

	other, cerr := lib.CreateQuery(open.Workbook, "other")
	if cerr != nil {
		t.Fatal(cerr)
	}

	// Unsaved edits of the open query are copied, not the file.
	w.Edited("SELECT 'unsaved'", 0, 0)

	if got, err := w.QueryText(open.Path); err != nil || got != "SELECT 'unsaved'" {
		t.Errorf("open query: %q, %v; want the editor text", got, err)
	}

	if err := os.WriteFile(other.Path, []byte("/* bqui\nid = \"x\"\n*/\nSELECT 'other'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got, err := w.QueryText(other.Path); err != nil || strings.TrimSpace(got) != "SELECT 'other'" {
		t.Errorf("other query: %q, %v; want its body without the header", got, err)
	}

	// With a draft open, a library path reads the file.
	if err := w.OpenDraft(bq.JobRef{Project: "p", JobID: "j"}, open.Workbook, "SELECT 'job'", time.Now()); err != nil {
		t.Fatal(err)
	}

	if got, err := w.QueryText(open.Path); err != nil || got == "SELECT 'job'" {
		t.Errorf("draft open: %q, %v; want the file body", got, err)
	}

	// Bound: one byte over store.MaxQueryBytes fails naming the limit; the
	// control at the limit reads.
	over, at := filepath.Join(tmp, "over.sql"), filepath.Join(tmp, "at.sql")

	for path, size := range map[string]int64{over: store.MaxQueryBytes + 1, at: store.MaxQueryBytes} {
		if err := os.WriteFile(path, []byte("SELECT 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := w.QueryText(over); !errors.Is(err, fsbound.ErrTooLarge) || !strings.Contains(err.Error(), "16.0 MiB limit") {
		t.Errorf("over the limit: %v; want ErrTooLarge naming the 16 MiB limit", err)
	}

	if got, err := w.QueryText(at); err != nil || len(got) != store.MaxQueryBytes {
		t.Errorf("at the limit: %d bytes, %v", len(got), err)
	}
}
