//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestOutlineCopy checks Edit ▸ Copy on an outline: copy: puts the hook's
// text for the selected item on the pasteboard, and validation disables
// Copy without a selection or when the hook has nothing to copy.
func TestOutlineCopy(t *testing.T) {
	onMain(t, func() {
		o := NewOutline(&stubOutlineSrc{items: []uint64{1, 2}}, OutlineOptions{
			Copy: func(item uint64) string {
				if item == 1 {
					return "`p.d.t`"
				}

				return ""
			},
		})
		o.Reload(0)

		copyItem := objc.Msg(objc.Msg(objc.Cls("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:",
			objc.String("Copy"), objc.Sel("copy:"), objc.String("c"))
		defer objc.Release(copyItem)

		valid := func() bool { return objc.Send[bool](o.View, "validateMenuItem:", copyItem) }

		if valid() {
			t.Error("Copy enabled without a selection")
		}

		o.Select(1)
		CopyToPasteboard("before")

		if !valid() {
			t.Error("Copy disabled on an item with text")
		}

		objc.Msg(o.View, "copy:", objc.Nil)

		if got := PasteboardString(); got != "`p.d.t`" {
			t.Errorf("pasteboard = %q after copy:", got)
		}

		o.Select(2)

		if valid() {
			t.Error("Copy enabled on an item without text")
		}

		// Other actions keep NSOutlineView's validation: Select All
		// follows allowsMultipleSelection.
		selectAll := objc.Msg(objc.Msg(objc.Cls("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:",
			objc.String("Select All"), objc.Sel("selectAll:"), objc.String("a"))
		defer objc.Release(selectAll)

		for _, multi := range []bool{false, true} {
			objc.Msg(o.View, "setAllowsMultipleSelection:", multi)

			if got := objc.Send[bool](o.View, "validateMenuItem:", selectAll); got != multi {
				t.Errorf("Select All with multiple selection %v: enabled = %v", multi, got)
			}
		}

		plain := NewOutline(&stubOutlineSrc{items: []uint64{1}}, OutlineOptions{})
		plain.Reload(0)
		plain.Select(1)

		if objc.Send[bool](plain.View, "validateMenuItem:", copyItem) {
			t.Error("Copy enabled on an outline without a Copy hook")
		}
	})
}
