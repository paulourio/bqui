//go:build darwin

package appkit

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// cmdClickOutline is a three-item outline in a window: OnCommandClick
// takes items 1 and 2 and records every item it sees; DragText gives item
// 1 a text and the others none.
func cmdClickOutline(seen *[]uint64) (*Outline, objc.ID) {
	o := NewOutline(&stubOutlineSrc{items: []uint64{1, 2, 3}}, OutlineOptions{
		OnCommandClick: func(item uint64) bool {
			*seen = append(*seen, item)

			return item != 3
		},
		DragText: func(item uint64) string {
			if item == 1 {
				return "`p.d.t`"
			}

			return ""
		},
	})
	win := NewWindow("outline-cmdclick", MakeRect(0, 0, 300, 300))
	AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
	o.Reload(0)
	objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

	return o, win
}

// TestOutlineCommandClick checks which clicks reach OnCommandClick and
// which of them the outline swallows: a ⌘-click the handler takes never
// reaches NSOutlineView (which would toggle the selection), and a
// ⌘-double-click acts once. NSOutlineView's tracking takes the click's
// mouse-up (ClickItem reports it) unless the outline swallowed the
// mouse-down. Plain clicks only check the handler: on an outline whose
// rows drag, the drag check leaves the mouse-up (see ClickItem).
func TestOutlineCommandClick(t *testing.T) {
	onMain(t, func() {
		SharedApplication()

		var seen []uint64

		o, win := cmdClickOutline(&seen)
		defer objc.Msg(win, "close")

		for _, c := range []struct {
			name       string
			item       uint64
			clicks     int
			flags      uint64
			wantSeen   []uint64
			wantHeldUp bool // the outline swallowed the click
		}{
			{"⌘-click taken", 1, 1, ModCommand, []uint64{1}, true},
			{"⌘-click declined", 3, 1, ModCommand, []uint64{3}, false},
			{"⇧⌘-click", 1, 1, ModCommand | ModShift, nil, false},
			{"⌥⌘-click", 2, 1, ModCommand | ModOption, nil, false},
		} {
			seen = nil

			if held := !ClickItem(o, c.item, c.clicks, c.flags); !slices.Equal(seen, c.wantSeen) || held != c.wantHeldUp {
				t.Errorf("%s: handler saw %v, swallowed %v; want %v, %v", c.name, seen, held, c.wantSeen, c.wantHeldUp)
			}
		}

		// Plain clicks, on a row that drags and one that does not, never
		// reach the handler.
		seen = nil

		ClickItem(o, 1, 1, 0)
		ClickItem(o, 2, 1, 0)

		if len(seen) != 0 {
			t.Errorf("plain clicks: handler saw %v", seen)
		}

		// A ⌘-double-click on a taken item: the second click is
		// swallowed without a second call.
		seen = nil

		first := !ClickItem(o, 2, 1, ModCommand)
		second := !ClickItem(o, 2, 2, ModCommand)

		if !slices.Equal(seen, []uint64{2}) || !first || !second {
			t.Errorf("⌘-double-click: handler saw %v, swallowed %v then %v; want [2], true, true", seen, first, second)
		}

		// The second click of a ⌘-double-click on another item than the
		// one taken goes to NSOutlineView.
		seen = nil

		if held := !ClickItem(o, 3, 2, ModCommand); len(seen) != 0 || held {
			t.Errorf("⌘-double-click on item 3 after item 2: handler saw %v, swallowed %v", seen, held)
		}
	})
}

// TestOutlineDragText checks the pasteboard writer AppKit asks for when a
// drag starts, and the copy-only drag operation.
func TestOutlineDragText(t *testing.T) {
	onMain(t, func() {
		SharedApplication()

		var seen []uint64

		o, win := cmdClickOutline(&seen)
		defer objc.Msg(win, "close")

		if got := DragString(o, 1); got != "`p.d.t`" {
			t.Errorf("item 1 drags %q", got)
		}

		if got := DragString(o, 2); got != "" {
			t.Errorf("item 2 (no text) drags %q", got)
		}

		for _, local := range []bool{true, false} {
			if got := objc.Send[uint64](o.View, "draggingSourceOperationMaskForLocal:", local); got != dragOperationCopy {
				t.Errorf("drag operations (local %v) = %#x, want copy", local, got)
			}
		}

		// Control: an outline without DragText drags nothing.
		plain := NewOutline(&stubOutlineSrc{items: []uint64{1}}, OutlineOptions{})
		plain.Reload(0)

		if got := DragString(plain, 1); got != "" {
			t.Errorf("outline without DragText drags %q", got)
		}
	})
}
