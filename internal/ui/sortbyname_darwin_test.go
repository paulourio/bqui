//go:build darwin

package ui

import (
	"path/filepath"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// TestSortByNameClearsOrder checks that a folder's menu greys out Sort by Name
// until the folder has a drag-and-drop order, and that the item clears it.
func TestSortByNameClearsOrder(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	fillWorkbook(t, lib, "reports", 2)

	onMain(t, func() {
		item := func() (appkit.MenuItem, bool) {
			id, ok := s.Workbooks.ID(filepath.Join(lib.Root, "reports"))
			if !ok {
				return appkit.MenuItem{}, false
			}

			for _, it := range s.Workbooks.menu(id) {
				if it.Title == "Sort by Name" {
					return it, true
				}
			}

			return appkit.MenuItem{}, false
		}

		s.Workbooks.rebuild()

		if it, ok := item(); !ok || !it.Disabled {
			t.Errorf("Sort by Name without a custom order: found %v, disabled %v; want it greyed out", ok, it.Disabled)
		}

		if err := lib.Reorder("reports", []string{"q00001.sql", "q00000.sql"}); err != nil {
			t.Fatal(err)
		}

		s.Workbooks.rebuild()

		it, ok := item()
		if !ok || it.Disabled {
			t.Fatalf("Sort by Name with a custom order: found %v, disabled %v; want it enabled", ok, it.Disabled)
		}

		it.Run()

		if lib.HasOrder("reports") {
			t.Error("Sort by Name kept the folder's custom order")
		}
	})
}
