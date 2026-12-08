//go:build darwin

package appkit

import (
	"strings"
	"testing"

	"github.com/ebitengine/purego"

	"github.com/paulourio/bqui/internal/objc"
)

var kvoObserverClass = objc.LazyClass("BQUITestKVOObserver", "NSObject", nil, func() []objc.Method {
	return []objc.Method{{
		Sel: "observeValueForKeyPath:ofObject:change:context:",
		Fn:  func(_ objc.ID, _ objc.SEL, _, _, _ objc.ID, _ uintptr) {},
	}}
})

func keyEvent(window objc.ID, chars string, flags uint64) objc.ID {
	return NewKeyEvent(EventKeyDown, flags, objc.Send[int64](window, "windowNumber"), chars, 38)
}

// TestWindowKeyHandler checks that a window made by NewWindow offers key
// equivalents to its handler, and that declining falls through to
// NSWindow without recursing while KVO has isa-swizzled the window (the
// main window's case, which overflowed the stack with objc.SendSuper).
func TestWindowKeyHandler(t *testing.T) {
	onMain(t, func() {
		app := objc.Msg(objc.Cls("NSApplication"), "sharedApplication")
		objc.Msg(app, "activateIgnoringOtherApps:", true)

		win := NewWindow("key-test", MakeRect(0, 0, 300, 200))
		defer objc.Msg(win, "close")

		obs := objc.Msg(objc.Msg(kvoObserverClass(), "alloc"), "init")
		objc.Msg(win, "addObserver:forKeyPath:options:context:", obs, objc.String("title"), uint64(1), uintptr(0))

		defer objc.Msg(win, "removeObserver:forKeyPath:", obs, objc.String("title"))

		// KVO hides its subclass from -class; the runtime shows it.
		getClass, err := objc.Symbol(objc.LibObjC, "object_getClass")
		if err != nil {
			t.Fatal(err)
		}

		dyn, _, _ := purego.SyscallN(getClass, uintptr(win))
		if name := objc.GoString(objc.Msg(objc.ID(dyn), "description")); !strings.Contains(name, "KVO") || !strings.Contains(name, "BQUIWindow") {
			t.Fatalf("observed window's class = %s, want KVO's subclass of BQUIWindow", name)
		}

		objc.Msg(win, "makeKeyAndOrderFront:", objc.Nil)

		var got []KeyEvent

		consume := true

		SetKeyEquivalentHandler(win, func(ev KeyEvent) bool {
			got = append(got, ev)

			return consume
		})
		defer keyHandlers.Delete(win)

		key := objc.Send[bool](win, "isKeyWindow")

		if ok := objc.Send[bool](win, "performKeyEquivalent:", keyEvent(win, "j", ModCommand)); key && (!ok || len(got) != 1 || got[0].Chars != "j" || got[0].Flags&ModCommand == 0) {
			t.Errorf("consumed ⌘J: returned %v, handler saw %+v", ok, got)
		}

		consume = false
		got = nil

		if ok := objc.Send[bool](win, "performKeyEquivalent:", keyEvent(win, "j", ModCommand)); ok {
			t.Error("declined ⌘J: NSWindow claimed it")
		}

		if key && len(got) != 1 {
			t.Errorf("declined ⌘J: handler called %d times", len(got))
		}

		if !key {
			t.Log("the window did not become key (no GUI session): only the fall-through path ran")
		}
	})
}

func TestSetToolbarToolTip(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		win := NewWindow("tooltip-test", MakeRect(0, 0, 600, 200))
		defer objc.Msg(win, "close")

		SetToolbar(win, "BQUIToolbarToolTipTest", []*ToolbarItem{
			{ID: "run", Kind: ToolbarButton, Label: "Run", Symbol: "play.fill", ToolTip: "Run (⌘↩)"},
		})

		if tip := ToolbarToolTip(win, "run"); tip != "Run (⌘↩)" {
			t.Fatalf("initial tooltip %q", tip)
		}

		SetToolbarToolTip(win, "run", "Run (⌘R)")

		if tip := ToolbarToolTip(win, "run"); tip != "Run (⌘R)" {
			t.Errorf("tooltip after SetToolbarToolTip = %q", tip)
		}

		if tip := ToolbarToolTip(win, "none"); tip != "" {
			t.Errorf("missing item tooltip = %q", tip)
		}
	})
}

func TestDetachContentReleasesHandlersAndRegistryStatsComplete(t *testing.T) {
	onMain(t, func() {
		win := NewWindow("detach-test", MakeRect(0, 0, 300, 200))
		defer objc.Msg(win, "close")

		SetKeyEquivalentHandler(win, func(KeyEvent) bool { return false })
		SetWindowCloseHandlers(win, WindowCloseHandlers{
			ShouldClose: func() bool { return true },
			WillClose:   func() {},
		})

		del := objc.Msg(win, "delegate")
		if del == objc.Nil {
			t.Fatal("window delegate not installed")
		}

		if _, ok := keyHandlers.Get(win); !ok {
			t.Fatal("keyHandler not registered")
		}

		if _, ok := windowDelegates.Get(del); !ok {
			t.Fatal("windowDelegate not registered")
		}

		DetachContent(win)

		if _, ok := keyHandlers.Get(win); ok {
			t.Error("keyHandler remained registered after DetachContent")
		}

		if _, ok := windowDelegates.Get(del); ok {
			t.Error("windowDelegate remained registered after DetachContent")
		}

		if got := objc.Msg(win, "delegate"); got != objc.Nil {
			t.Errorf("window delegate = %#x after DetachContent, want nil", got)
		}
	})

	seen := make(map[string]bool)
	for _, s := range RegistryStats() {
		seen[s.Name] = true
	}

	for _, want := range []string{"cellFills", "pillCells", "popUps", "viewLists", "tableHeaders", "bodyDelegates", "boxOverlays", "textScrollViews"} {
		if !seen[want] {
			t.Errorf("RegistryStats missing %q", want)
		}
	}
}
