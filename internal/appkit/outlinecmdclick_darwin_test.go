//go:build darwin

package appkit

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// cmdClickOutline is a three-item outline in a window: OnCommandClick
// takes items 1 and 2 and records every item it sees.
func cmdClickOutline(seen *[]uint64) (*Outline, objc.ID) {
	o := NewOutline(&stubOutlineSrc{items: []uint64{1, 2, 3}}, OutlineOptions{
		OnCommandClick: func(item uint64) bool {
			*seen = append(*seen, item)

			return item != 3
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
// mouse-down.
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
