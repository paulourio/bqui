package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// TestWorkspaceSiblings opens a second window's workspace beside the
// first: it gets its own tab row and a new query in the workbook asked
// for, both windows restore their own query on relaunch, and Forget drops
// the second row without touching its query file.
func TestWorkspaceSiblings(t *testing.T) {
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	open := func(tab string) *Workspace {
		w, oerr := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", TabID: tab, Delay: time.Hour})
		if oerr != nil {
			t.Fatal(oerr)
		}

		return w
	}

	first := open(store.FirstWindow)
	q1, _ := first.CurrentQuery()

	second, err := first.Sibling("w-2", q1.Workbook)
	if err != nil {
		t.Fatal(err)
	}

	q2, ok := second.CurrentQuery()
	if !ok || q2.Path == q1.Path || q2.Workbook != q1.Workbook || second.Tab().ID != "w-2" {
		t.Fatalf("second window: query %+v (first %+v), tab %q", q2, q1, second.Tab().ID)
	}

	qs, _, _ := lib.Queries(q1.Workbook)
	if len(qs) != 2 {
		t.Errorf("the workbook holds %d queries, want 2 (no stray Untitled)", len(qs))
	}

	second.Edited("SELECT 2", 0, 0)

	for _, w := range []*Workspace{first, second} {
		if err = w.Flush(); err != nil {
			t.Fatal(err)
		}
	}

	if got, _ := open(store.FirstWindow).CurrentQuery(); got.Path != q1.Path {
		t.Errorf("first window reopened %s, want %s", got.Path, q1.Path)
	}

	if got, _ := open("w-2").CurrentQuery(); got.Path != q2.Path {
		t.Errorf("second window reopened %s, want %s", got.Path, q2.Path)
	}

	if err = second.Forget(); err != nil {
		t.Fatal(err)
	}

	tabs, _ := db.Tabs(t.Context())
	if len(tabs) != 1 || tabs[0].ID != store.FirstWindow {
		t.Errorf("tabs after Forget = %+v, want only %s", tabs, store.FirstWindow)
	}

	if _, body, err := store.ReadQuery(q2.Path); err != nil || body != "SELECT 2\n" {
		t.Errorf("the forgotten window's query = %q, %v; it must stay", body, err)
	}
}
