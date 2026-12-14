//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// SearchNavigation's unbind removes the delegate and its handler, does
// nothing a second time, and is safe after the field was freed, whose
// handler goes with it.
func TestSearchNavigationUnbindIsIdempotent(t *testing.T) {
	onMain(t, func() {
		before := searchKeyHandlers.Len()

		var unbind func()
		objc.WithPool(func() {
			field := objc.Retain(NewSearchField("find", nil))
			unbind = SearchNavigation(field, func(string) bool { return true })
			if objc.Msg(field, "delegate") == objc.Nil {
				t.Fatal("SearchNavigation did not install delegate")
			}

			unbind()
			unbind()
			if objc.Msg(field, "delegate") != objc.Nil {
				t.Error("delegate still set after unbind")
			}
			objc.Release(field)
		})

		if got := searchKeyHandlers.Len(); got != before {
			t.Errorf("searchKeyHandlers len after unbind = %d, want %d", got, before)
		}

		// Calling unbind after field has already been deallocated must be a safe no-op.
		objc.WithPool(func() {
			field := objc.Retain(NewSearchField("find2", nil))
			unbind = SearchNavigation(field, func(string) bool { return false })
			objc.Release(field)
		})
		unbind()

		if got := searchKeyHandlers.Len(); got != before {
			t.Errorf("searchKeyHandlers len after field dealloc = %d, want %d", got, before)
		}
	})
}
