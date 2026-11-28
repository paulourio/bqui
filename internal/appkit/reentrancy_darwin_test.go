//go:build darwin

package appkit

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// swapReentrancyRecord gives the caller an empty record and a buffer for
// the stacks; the returned func restores both. Call both on the main thread.
func swapReentrancyRecord() (*bytes.Buffer, func()) {
	var buf bytes.Buffer

	oldOps, oldOut := reentrantOps, reentrancyOut
	reentrantOps, reentrancyOut = nil, &buf

	return &buf, func() { reentrantOps, reentrancyOut = oldOps, oldOut }
}

// reentrantSrc selects a row from tableView:viewForTableColumn:row: once.
// (Changing the row count there would throw inside AppKit.)
type reentrantSrc struct {
	tbl  *Table
	done bool
}

func (*reentrantSrc) NumberOfRows() int { return 2 }

func (s *reentrantSrc) CellText(int, string) CellText {
	if s.tbl != nil && !s.done {
		s.done = true
		s.tbl.SelectRows(0, 0)
	}

	return CellText{Text: "x"}
}

func (*reentrantSrc) RowSeparator(int) bool { return false }

// TestCheckReentrancyRecordsOnlyInsideDelegates checks that mutations are
// recorded only while a delegate callback runs, including the real path
// through an NSTableView data source callback.
//
// Failures use t.Error and return: t.Fatal inside onMain would stop the
// main run loop and hang the test binary.
func TestCheckReentrancyRecordsOnlyInsideDelegates(t *testing.T) {
	onMain(t, func() {
		buf, restore := swapReentrancyRecord()
		defer restore()

		checkReentrancy("outside")

		if got := ReentrantMutations(); len(got) != 0 || buf.Len() != 0 {
			t.Errorf("outside a delegate: recorded %v, wrote %d bytes", got, buf.Len())

			return
		}

		func() {
			defer enterDelegate()()

			checkReentrancy("inside")
		}()

		if got := ReentrantMutations(); !slices.Equal(got, []string{"inside"}) {
			t.Errorf("inside a delegate: recorded %v, want [inside]", got)

			return
		}

		if !strings.Contains(buf.String(), `"inside" inside a delegate callback`) {
			t.Errorf("stack output missing the op: %q", buf.String())
		}

		src := &reentrantSrc{}
		tbl := NewTable(src, TableOptions{})
		win := NewWindow("reentrancy-test", MakeRect(0, 0, 300, 200))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "a", Title: "A", Width: 100}})

		src.tbl = tbl
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", int64(0), int64(0), true)

		if !src.done {
			t.Error("tableView:viewForTableColumn:row: never ran")

			return
		}

		want := []string{"inside", "table select"}
		if got := ReentrantMutations(); !slices.Equal(got, want) {
			t.Errorf("after the data source callback: recorded %v, want %v", got, want)
		}

		for range maxReentrantOps + 10 {
			func() {
				defer enterDelegate()()

				checkReentrancy("flood")
			}()
		}

		if got := len(ReentrantMutations()); got != maxReentrantOps {
			t.Errorf("record grew to %d, want the cap %d", got, maxReentrantOps)
		}
	})
}
