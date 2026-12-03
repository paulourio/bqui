package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/store"
)

// TestSaveAsInvalidatesLibraryListings saves the open query under a new
// name in its workbook: the cached listing (⌘1–⌘9) shows the new file.
func TestSaveAsInvalidatesLibraryListings(t *testing.T) {
	w, lib := runAgainWorkspace(t)
	open, _ := w.CurrentQuery()

	before, _, err := lib.CachedQueries(open.Workbook)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(filepath.Dir(open.Path), "saved as.sql")
	if err = w.SaveAs(path, "", ""); err != nil {
		t.Fatal(err)
	}

	after, _, err := lib.CachedQueries(open.Workbook)
	if err != nil || len(after) != len(before)+1 || !slices.ContainsFunc(after, func(q store.Query) bool { return q.Path == path }) {
		t.Errorf("listing after SaveAs = %d queries (%v), want %d with %s", len(after), err, len(before)+1, path)
	}
}
