//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

func TestAppDelegateDockMenuAndReopen(t *testing.T) {
	onMain(t, func() {
		app := SharedApplication()

		prevDelegate := objc.Msg(app, "delegate")
		defer objc.Msg(app, "setDelegate:", prevDelegate)

		fired := 0
		var reopenArgs []bool

		SetDelegate(app, &AppDelegate{
			DockMenu: func() []MenuItem {
				return []MenuItem{
					{Title: "New Window", ID: "bqui.dockNewWindow", Run: func() { fired++ }},
				}
			},
			ShouldHandleReopen: func(hasVisible bool) bool {
				reopenArgs = append(reopenArgs, hasVisible)

				return true
			},
		})

		del := objc.Msg(app, "delegate")

		// Dock menu returns an NSMenu whose item invokes the Go callback.
		menu := objc.Msg(del, "applicationDockMenu:", app)
		if menu == objc.Nil {
			t.Fatal("applicationDockMenu: returned nil")
		}

		if n := objc.Send[int64](menu, "numberOfItems"); n != 1 {
			t.Fatalf("dock menu has %d items, want 1", n)
		}

		item := objc.Msg(menu, "itemAtIndex:", int64(0))
		if got := objc.GoString(objc.Msg(item, "title")); got != "New Window" {
			t.Fatalf("dock menu item title = %q, want %q", got, "New Window")
		}

		objc.Msg(menu, "performActionForItemAtIndex:", int64(0))
		if fired != 1 {
			t.Fatalf("dock menu action fired %d times, want 1", fired)
		}

		// Reopen forwards hasVisibleWindows and returns true.
		if !objc.Send[bool](del, "applicationShouldHandleReopen:hasVisibleWindows:", app, true) {
			t.Error("reopen(true) returned false")
		}

		if !objc.Send[bool](del, "applicationShouldHandleReopen:hasVisibleWindows:", app, false) {
			t.Error("reopen(false) returned false")
		}

		if len(reopenArgs) != 2 || !reopenArgs[0] || reopenArgs[1] {
			t.Fatalf("reopenArgs = %v, want [true false]", reopenArgs)
		}
	})
}
