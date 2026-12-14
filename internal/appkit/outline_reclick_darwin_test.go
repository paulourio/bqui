//go:build darwin

package appkit

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

type outlineReclickLog struct {
	sel []uint64
	re  []uint64
}

type expandableOutlineSrc struct {
	roots    []uint64
	children map[uint64][]uint64
}

func (s *expandableOutlineSrc) Children(parent uint64) []uint64 {
	if parent == 0 {
		return s.roots
	}

	return s.children[parent]
}

func (s *expandableOutlineSrc) Expandable(item uint64) bool {
	return len(s.children[item]) > 0
}

func (*expandableOutlineSrc) Cell(_ uint64) OutlineCell {
	return OutlineCell{Title: "item"}
}

func reclickOutline(log *outlineReclickLog, reclick bool) (*Outline, objc.ID) {
	src := &expandableOutlineSrc{
		roots:    []uint64{1, 2, 3},
		children: map[uint64][]uint64{1: {10, 11}},
	}

	opts := OutlineOptions{
		OnSelect: func(item uint64) { log.sel = append(log.sel, item) },
	}
	if reclick {
		opts.OnReclick = func(item uint64) { log.re = append(log.re, item) }
	}

	o := NewOutline(src, opts)
	win := NewWindow("outline-reclick", MakeRect(0, 0, 300, 300))
	AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
	o.Reload(0)
	// Give the window a real windowNumber so macOS 26's postEvent:atStart:
	// keeps synthesized mouse-up locations in window coordinates.
	objc.Msg(win, "orderBack:", objc.Nil)
	objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

	return o, win
}

func selectOutlineOnly(o *Outline, items ...uint64) {
	set := objc.Msg(objc.Cls("NSMutableIndexSet"), "indexSet")
	for _, item := range items {
		if row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item)); row >= 0 {
			objc.Msg(set, "addIndex:", uint64(row))
		}
	}

	objc.Msg(o.View, "selectRowIndexes:byExtendingSelection:", set, false)
}

func outlineMouseEventAt(o *Outline, kind, item uint64, clicks int, flags uint64, inDisclosure bool) objc.ID {
	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	r := objc.Send[Rect](o.View, "rectOfRow:", row)
	pt := Point{X: r.Origin.X + r.Size.Width/2, Y: r.Origin.Y + r.Size.Height/2}

	if inDisclosure {
		dc := objc.Send[Rect](o.View, "frameOfOutlineCellAtRow:", row)
		pt = Point{X: dc.Origin.X + dc.Size.Width/2, Y: dc.Origin.Y + dc.Size.Height/2}
	}

	at := objc.Send[Point](o.View, "convertPoint:toView:", pt, objc.Nil)

	return objc.Msg(objc.Cls("NSEvent"),
		"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
		kind, at, flags, 0.0, objc.Send[int64](objc.Msg(o.View, "window"), "windowNumber"),
		objc.Nil, int64(0), int64(clicks), float32(1))
}

func outlineMouseDownAt(o *Outline, item uint64, clicks int, flags uint64, inDisclosure bool) objc.ID {
	return outlineMouseEventAt(o, eventLeftMouseDown, item, clicks, flags, inDisclosure)
}

func TestOutlineReclickedItem(t *testing.T) {
	var log outlineReclickLog

	onMain(t, func() {
		SharedApplication()

		o, win := reclickOutline(&log, true)
		defer objc.Msg(win, "close")

		for _, c := range []struct {
			name              string
			before, selected  []uint64
			item              uint64
			upItem            uint64
			clicks            int
			flags             uint64
			toggleExpandAfter bool
			inDisclosure      bool
			want              uint64
		}{
			{"plain click on the selected item", []uint64{2}, []uint64{2}, 2, 0, 1, 0, false, false, 2},
			{"plain click with mouse-up on same row", []uint64{2}, []uint64{2}, 2, 2, 1, 0, false, false, 2},
			{"plain click dragged and released off row", []uint64{2}, []uint64{2}, 2, 3, 1, 0, false, false, 0},
			{"click on another item", []uint64{2}, []uint64{3}, 3, 0, 1, 0, false, false, 0},
			{"click on an item that was not selected", nil, []uint64{2}, 2, 0, 1, 0, false, false, 0},
			{"second click of a double-click", []uint64{2}, []uint64{2}, 2, 0, 2, 0, false, false, 0},
			{"command-click", []uint64{2}, nil, 2, 0, 1, ModCommand, false, false, 0},
			{"shift-click", []uint64{2}, []uint64{2}, 2, 0, 1, ModShift, false, false, 0},
			{"option-click", []uint64{2}, []uint64{2}, 2, 0, 1, ModOption, false, false, 0},
			{"control-click", []uint64{2}, []uint64{2}, 2, 0, 1, ModControl, false, false, 0},
			{"one of two selected items", []uint64{2, 3}, []uint64{2}, 2, 0, 1, 0, false, false, 0},
			{"expansion toggled during click", []uint64{1}, []uint64{1}, 1, 0, 1, 0, true, false, 0},
			{"click in disclosure triangle", []uint64{1}, []uint64{1}, 1, 0, 1, 0, false, true, 0},
		} {
			o.Collapse(1, true)
			selectOutlineOnly(o, c.before...)
			before := o.soleSelectedItem()
			wasExpanded := before != 0 && o.IsExpanded(before)

			selectOutlineOnly(o, c.selected...)

			if c.toggleExpandAfter {
				o.Expand(1, false)
			}

			ev := outlineMouseDownAt(o, c.item, c.clicks, c.flags, c.inDisclosure)
			endEv := objc.Nil
			if c.upItem != 0 {
				endEv = outlineMouseEventAt(o, eventLeftMouseUp, c.upItem, c.clicks, c.flags, false)
			}

			if got := o.reclickedItem(before, wasExpanded, ev, endEv); got != c.want {
				t.Errorf("%s: reclickedItem = %d, want %d", c.name, got, c.want)
			}
		}
	})
}

func TestOutlineReclickWiring(t *testing.T) {
	var (
		log outlineReclickLog
		o   *Outline
		win objc.ID
	)

	onMain(t, func() {
		SharedApplication()

		o, win = reclickOutline(&log, true)
		selectOutlineOnly(o, 2)
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	// Wait for the selection change above to post its OnSelect, then reset log.
	onMain(t, func() {
		log = outlineReclickLog{}
		ClickItem(o, 2, 1, 0)
	})
	onMain(t, func() {
		if len(log.sel) != 0 || !slices.Equal(log.re, []uint64{2}) {
			t.Errorf("click on selected item: got sel=%v re=%v, want sel=[] re=[2]", log.sel, log.re)
		}

		// Selecting an expandable item and clicking its disclosure triangle must
		// not fire OnReclick.
		selectOutlineOnly(o, 1)
	})
	onMain(t, func() {
		log = outlineReclickLog{}

		ev := outlineMouseDownAt(o, 1, 1, 0, true)
		up := objc.Msg(objc.Cls("NSEvent"),
			"mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
			eventLeftMouseUp, objc.Send[Point](ev, "locationInWindow"), uint64(0), 0.0,
			objc.Send[int64](win, "windowNumber"), objc.Nil, int64(0), int64(1), float32(1))
		objc.Msg(SharedApplication(), "postEvent:atStart:", up, false)
		objc.Msg(o.View, "mouseDown:", ev)

		const mouseUpMask = uint64(1) << eventLeftMouseUp
		objc.Msg(SharedApplication(), "nextEventMatchingMask:untilDate:inMode:dequeue:",
			mouseUpMask, objc.Msg(objc.Cls("NSDate"), "distantPast"), objc.String("kCFRunLoopDefaultMode"), true)
	})
	onMain(t, func() {
		if len(log.re) != 0 {
			t.Errorf("disclosure triangle click fired OnReclick: %v", log.re)
		}

		// A pasteboard drag initiated during mouseDown: must suppress OnReclick.
		o.opts.DragText = func(uint64) string { return "`p.d.t`" }
		selectOutlineOnly(o, 2)
		controller := objc.Msg(o.View, "dataSource")
		_ = outlinePasteboardWriter(controller, 0, o.View, objc.Number(2))
		if !o.dragged {
			t.Error("outlinePasteboardWriter did not mark outline as dragged")
		}
	})
}

func TestOutlineClickWithoutReclick(t *testing.T) {
	var log outlineReclickLog

	onMain(t, func() {
		SharedApplication()

		o, win := reclickOutline(&log, false)
		defer objc.Msg(win, "close")

		selectOutlineOnly(o, 2)
		ClickItem(o, 2, 1, 0)

		if got := o.Selected(); got != 2 {
			t.Errorf("selected %d, want 2", got)
		}
	})
}
