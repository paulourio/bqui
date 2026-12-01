//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

func TestPopoverShowCloseAndRelease(t *testing.T) {
	onMain(t, func() {
		win := NewPlainWindow("Popover Test", MakeRect(100, 100, 400, 200))
		defer objc.Msg(win, "close")

		anchor := NewView()
		objc.Msg(anchor, "setFrame:", MakeRect(20, 10, 80, 24))
		objc.Msg(objc.Msg(win, "contentView"), "addSubview:", anchor)
		objc.Msg(win, "orderFront:", objc.Nil)

		content := NewView()
		lbl := Label("Popover body", 12)
		AddFilling(content, lbl, 8)

		closed := 0
		pop := NewPopover(content, 240, 120, func() { closed++ })
		pop.SetAnimates(false)

		if pop.Shown() {
			t.Fatal("popover shown before Show")
		}

		pop.Show(anchor, EdgeMaxY)
		if !pop.Shown() {
			t.Fatal("popover not shown after Show")
		}

		pop.Close()
		if pop.Shown() {
			t.Fatal("popover still shown after Close")
		}

		if closed != 1 {
			t.Errorf("onClose called %d times, want 1", closed)
		}

		pop.Toggle(anchor, EdgeMaxY)
		if !pop.Shown() {
			t.Fatal("popover not shown after Toggle")
		}

		pop.Release()
		if pop.Shown() || pop.ID() != objc.Nil {
			t.Fatalf("after Release: shown=%v id=%v", pop.Shown(), pop.ID())
		}
	})
}
