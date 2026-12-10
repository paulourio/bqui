//go:build darwin

package ui

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
)

// TestUnifiedSidebarHeadsFollowUIFontSize checks that the section heads
// (Folders, Current Query, Explorer) grow and shrink with the interface
// size as the other rows do, while keeping the source-list group style.
// AppKit draws a group row's textField in its own section font whatever
// font the field has, so the test reads the font the head draws in, not
// the textField's.
func TestUnifiedSidebarHeadsFollowUIFontSize(t *testing.T) {
	const big = 18.0

	ratio := big / theme.DefaultUIFontSize
	near := func(got, want float64) bool { return math.Abs(got-want) < 0.01 }

	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	fillWorkbook(t, lib, "reports", 1)
	t.Cleanup(func() { onMain(t, func() { appkit.SetUIFontSize(theme.DefaultUIFontSize) }) })

	// read draws the window and returns the head's and a row's text size,
	// with the faults of the rows' group style.
	read := func(when string) (head, row float64) {
		objc.Msg(s.Window, "displayIfNeeded")

		for _, fault := range rootStyleFaults(s.unified, when, true) {
			t.Error(fault)
		}

		return s.SidebarFonts()
	}

	// heights returns the first head row's height and the first other
	// row's.
	heights := func() (head, row float64) {
		u := s.unified

		for r := range u.Outline.Rows() {
			n := u.nodes[objc.Uint64(objc.Msg(u.Outline.View, "itemAtRow:", r))]
			h := objc.Send[appkit.Rect](u.Outline.View, "rectOfRow:", r).Size.Height

			switch {
			case n.header && head == 0:
				head = h
			case !n.header && row == 0:
				row = h
			}
		}

		return head, row
	}

	var baseHead, baseRow, bigHead, bigRow, backHead float64

	var headH, rowH [3]float64

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
		s.unified.Refresh()
	})
	pumpMain(t)
	onMain(t, func() {
		baseHead, baseRow = read("default size")
		headH[0], rowH[0] = heights()
	})

	if want := 11.0; !near(baseHead, want) || !near(baseRow, theme.DefaultUIFontSize) {
		t.Fatalf("default size: head %.2f pt, row %.2f pt, want %.0f and %.0f", baseHead, baseRow, want, theme.DefaultUIFontSize)
	}

	change := func(size float64) {
		onMain(t, func() {
			old := appkit.UIFontSize()
			appkit.SetUIFontSize(size)
			rescaleWindows([]*Shell{s}, old)
		})
		pumpMain(t)
	}

	change(big)
	onMain(t, func() {
		bigHead, bigRow = read("18 pt")
		headH[1], rowH[1] = heights()
	})

	if !near(bigRow, baseRow*ratio) || !near(bigHead, baseHead*ratio) {
		t.Errorf("at %v pt: head %.2f pt, row %.2f pt, want %.2f and %.2f", big, bigHead, bigRow, baseHead*ratio, baseRow*ratio)
	}

	change(theme.DefaultUIFontSize)
	onMain(t, func() {
		backHead, _ = read("back at the default")
		headH[2], rowH[2] = heights()
	})

	if !near(backHead, baseHead) {
		t.Errorf("back at the default: head %.2f pt, want %.2f", backHead, baseHead)
	}

	// The head rows keep AppKit's 19 pt at the default size and grow with
	// the interface size as the other rows do (AppKit alone keeps them at
	// 19 pt at every size).
	wantHead := [3]float64{19, math.Ceil(19 * ratio), 19}
	wantRow := [3]float64{24, math.Ceil(24 * ratio), 24}

	if headH != wantHead || rowH != wantRow {
		t.Errorf("head rows %v pt, other rows %v pt (default, %v pt, default), want %v and %v",
			headH, rowH, big, wantHead, wantRow)
	}
}
