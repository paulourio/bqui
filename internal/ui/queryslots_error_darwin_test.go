//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// TestQuerySlotListingError makes the open query's workbook unreadable:
// the slots go disabled and the status bar says why, once however many
// validations follow, and again after a good read. The warning is posted
// after validation returns, and leaves an app error banner in Results up.
func TestQuerySlotListingError(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	dir := filepath.Join(lib.Root, "wb")

	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	warnings := func() int {
		n := 0

		for _, m := range s.Bar.Recent() {
			if strings.HasPrefix(m.Text, "Can't list workbook “wb”") {
				n++
			}
		}

		return n
	}

	// validate asks for every slot, as menu validation does, and returns
	// how many are enabled and how many listing warnings were posted
	// once the main loop turned. A warning posted during validation
	// itself is an error.
	validate := func() (enabled, posted int) {
		t.Helper()

		onMain(t, func() {
			before := warnings()

			for n := 1; n <= app.QuerySlots; n++ {
				if _, ok := s.querySlot(n); ok {
					enabled++
				}
			}

			if during := warnings() - before; during != 0 {
				t.Errorf("%d warnings posted during validation, want 0", during)
			}
		})
		onMain(t, func() { posted = warnings() })

		return enabled, posted
	}

	// An unrelated app error shows in Results all along.
	onMain(t, func() { s.Results.ShowProblem(app.Problem{Title: "Something else went wrong"}) })

	defer onMain(t, func() {
		if !s.Results.problem {
			t.Error("the listing warning cleared the Results error banner")
		}
	})

	// lock makes the folder unreadable. A mode change leaves the folder's
	// time alone, so the cached listing would still serve: Invalidate, as
	// coming to the front does, so that the next lookup reads the folder.
	lock := func() {
		t.Helper()

		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}

		lib.Invalidate()
	}

	if n, w := validate(); n == 0 || w != 0 {
		t.Fatalf("readable: %d slots, %d warnings; want some, none", n, w)
	}

	lock()

	for range 3 {
		if n, w := validate(); n != 0 || w != 1 {
			t.Errorf("unreadable: %d slots, %d warnings; want 0, 1", n, w)
		}
	}

	// No Invalidate here: a failed read is not cached, so the next
	// lookup reads the folder anyway.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	if n, w := validate(); n == 0 || w != 1 {
		t.Errorf("readable again: %d slots, %d warnings; want some, 1", n, w)
	}

	lock()

	if n, w := validate(); n != 0 || w != 2 {
		t.Errorf("unreadable again: %d slots, %d warnings; want 0, 2", n, w)
	}
}
