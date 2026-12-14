//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// A tab bar too narrow for its insets picks the tab on the clicked side,
// and clicks on a bar without tabs or without a handler do nothing.
func TestTabBarClicksWithoutRoomTabsOrHandler(t *testing.T) {
	onMain(t, func() {
		var picked int
		tb := NewTabBar([]string{"One", "Two"}, func(i int) { picked = i })
		// Width == 4 == 2*tabInset -> w == 0 -> right-side click picks last tab on both arm64 and amd64.
		objc.Msg(tb.View, "setFrameSize:", Size{Width: 4, Height: 26})
		tb.MouseDown(Point{X: 3.5, Y: 13})
		if picked != 1 {
			t.Errorf("right-side click at Width=4pt picked tab %d, want 1", picked)
		}
		tb.MouseDown(Point{X: 0.5, Y: 13})
		if picked != 0 {
			t.Errorf("left-side click at Width=4pt picked tab %d, want 0", picked)
		}

		empty := NewTabBar(nil, nil)
		objc.Msg(empty.View, "setFrameSize:", Size{Width: 100, Height: 26})
		empty.MouseDown(Point{X: 10, Y: 13})

		nilChange := NewTabBar([]string{"One", "Two"}, nil)
		objc.Msg(nilChange.View, "setFrameSize:", Size{Width: 100, Height: 26})
		nilChange.MouseDown(Point{X: 80, Y: 13})
	})
}
