package app

import (
	"path/filepath"
	"testing"
)

// TestWorkspaceUntitledKeys: each unlinked buffer has its own document
// key, so the editor's late report for one (tagged with its key) does
// not land on the next; a buffer opened after a linked query does not
// take that query's key either.
func TestWorkspaceUntitledKeys(t *testing.T) {
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "queries")
	w := openWorkspace(t, filepath.Join(tmp, "bqui.db"), dir)

	w.New()
	first := w.DocKey()
	w.Edited("SELECT 'first'", 0, 0)

	w.New()

	second := w.DocKey()
	if second == first {
		t.Fatalf("two unlinked buffers share the key %q", first)
	}

	late := "SELECT 'first, typed late'"
	w.EditedDoc(first, &late, 0, 0)

	if got := w.Tab().SQL; got != "" {
		t.Errorf("the first buffer's late report changed the second: %q", got)
	}

	path := filepath.Join(dir, "linked.sql")
	if err := w.SaveAs(path, "", "p"); err != nil {
		t.Fatal(err)
	}

	linked := w.DocKey()
	w.New()

	if key := w.DocKey(); key == linked {
		t.Errorf("a new buffer after a linked query kept its key %q", key)
	}

	w.EditedDoc(linked, &late, 0, 0)

	if got := w.Tab().SQL; got != "" {
		t.Errorf("the linked query's late report changed the new buffer: %q", got)
	}
}
