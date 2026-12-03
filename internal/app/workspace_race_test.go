package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// An autosave of query A that ends while the window switches to query B
// must not link B's text to A's file: the next save would overwrite A
// with B.
func TestAutosaveDuringSwitchKeepsFiles(t *testing.T) {
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	a, err := lib.CreateQuery(wb.Name, "SELECT 'a'")
	if err != nil {
		t.Fatal(err)
	}

	b, err := lib.CreateQuery(wb.Name, "SELECT 'b'")
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = w.Open(a.Path); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 'a edited'", 0, 0)

	// The main thread opens B while the autosave of A is between its
	// file write and its relink.
	w.afterWrite = func() {
		w.afterWrite = nil

		if _, oerr := w.Open(b.Path); oerr != nil {
			t.Error(oerr)
		}
	}

	if err = w.Flush(); err != nil {
		t.Fatal(err)
	}

	if tab := w.Tab(); tab.File != b.Path || strings.TrimSpace(tab.SQL) != "SELECT 'b'" || w.Dirty() {
		t.Fatalf("after the switch: tab %q %q, dirty %v; want B, saved", tab.File, tab.SQL, w.Dirty())
	}

	if err = w.Flush(); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ path, want string }{{a.Path, "SELECT 'a edited'"}, {b.Path, "SELECT 'b'"}} {
		if _, body, rerr := store.ReadQuery(c.path); rerr != nil || strings.TrimSpace(body) != c.want {
			t.Errorf("%s holds %q (%v), want %q", filepath.Base(c.path), body, rerr, c.want)
		}
	}
}
