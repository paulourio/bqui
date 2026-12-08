//go:build darwin

package appkit

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

type dragTestSource struct {
	kids map[uint64][]uint64
}

func (s dragTestSource) Children(parent uint64) []uint64 { return s.kids[parent] }
func (s dragTestSource) Expandable(item uint64) bool     { return len(s.kids[item]) > 0 }
func (s dragTestSource) Cell(_ uint64) OutlineCell       { return OutlineCell{Title: "node"} }

var fakeDragInfoPboards objc.Registry[objc.ID]

var fakeDragInfoClass = objc.LazyClass("BQUIFakeDraggingInfo", "NSObject", nil, func() []objc.Method {
	return []objc.Method{
		{Sel: "draggingPasteboard", Fn: func(self objc.ID, _ objc.SEL) objc.ID {
			pb, _ := fakeDragInfoPboards.Get(self)

			return pb
		}},
	}
})

func newFakeDraggingInfo(pboard objc.ID) objc.ID {
	obj := objc.Msg(objc.Msg(fakeDragInfoClass(), "alloc"), "init")
	fakeDragInfoPboards.Bind(obj, pboard)

	return objc.Msg(obj, "autorelease")
}

func TestOutlineDragAndSpringLoad(t *testing.T) {
	src := dragTestSource{
		kids: map[uint64][]uint64{
			0: {1, 2, 3},
			1: {10},
		},
	}

	var (
		o            *Outline
		win          objc.ID
		pboard       objc.ID
		accepted     [3]int
		validateHits int
	)

	onMain(t, func() {
		o = NewOutline(src, OutlineOptions{
			DragText: func(item uint64) string {
				if item == 3 {
					return "project.dataset.table"
				}

				return ""
			},
			DragItem: func(item uint64) bool {
				return item == 2 || item == 10
			},
			ValidateDrop: func(_, target uint64, index int) (bool, uint64, int) {
				validateHits++
				if target == 0 && index > 2 {
					return true, 0, 2
				}

				return true, target, index
			},
			AcceptDrop: func(dragged, target uint64, index int) bool {
				accepted = [3]int{int(dragged), int(target), index}

				return true
			},
		})
		win = NewWindow("outline-drag-test", MakeRect(0, 0, 300, 200))
		AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
		o.Reload(0)

		ctl := objc.Msg(o.View, "dataSource")

		// Item 3 uses DragText (NSString), item 2 uses DragItem (NSPasteboardItem),
		// item 1 is undraggable (nil).
		w3 := objc.Msg(ctl, "outlineView:pasteboardWriterForItem:", o.View, objc.Number(3))
		if w3 == objc.Nil || objc.GoString(w3) != "project.dataset.table" {
			t.Errorf("DragText writer = %v (%q), want NSString", w3, objc.GoString(w3))

			return
		}

		if w1 := objc.Msg(ctl, "outlineView:pasteboardWriterForItem:", o.View, objc.Number(1)); w1 != objc.Nil {
			t.Errorf("undraggable item returned writer %v, want nil", w1)

			return
		}

		w2 := objc.Msg(ctl, "outlineView:pasteboardWriterForItem:", o.View, objc.Number(2))
		if w2 == objc.Nil {
			t.Error("DragItem writer = nil, want NSPasteboardItem")

			return
		}

		pboard = objc.Msg(objc.Cls("NSPasteboard"), "pasteboardWithUniqueName")
		objc.Msg(pboard, "clearContents")
		objc.Send[bool](pboard, "writeObjects:", objc.Array(w2))

		other := NewOutline(src, OutlineOptions{})
		if id, ok := other.draggedItemFromPasteboard(pboard); ok || id != 0 {
			t.Errorf("other outline decoded foreign drag payload: %d %v", id, ok)

			return
		}

		info := newFakeDraggingInfo(pboard)
		op := objc.Send[uint64](ctl, "outlineView:validateDrop:proposedItem:proposedChildIndex:", o.View, info, objc.Nil, int64(5))
		if op != dragOperationMove || validateHits != 1 {
			t.Errorf("validateDrop op = %d, hits = %d; want %d, 1", op, validateHits, dragOperationMove)

			return
		}

		if ok := objc.Send[bool](ctl, "outlineView:acceptDrop:item:childIndex:", o.View, info, objc.Number(1), int64(-1)); !ok {
			t.Error("acceptDrop returned false")

			return
		}

		if accepted != [3]int{2, 1, -1} {
			t.Errorf("accepted = %v, want [2 1 -1]", accepted)

			return
		}

		// Cancelled spring-load: hover over collapsed folder 1, then exit before 500 ms.
		if o.IsExpanded(1) {
			t.Error("folder 1 started expanded")

			return
		}

		_ = objc.Send[uint64](ctl, "outlineView:validateDrop:proposedItem:proposedChildIndex:", o.View, info, objc.Number(1), int64(-1))
		objc.Msg(o.View, "draggingExited:", info)
	})
	defer onMain(t, func() {
		if pboard != objc.Nil {
			objc.Msg(pboard, "releaseGlobally")
		}

		if win != objc.Nil {
			objc.Msg(win, "close")
		}
	})

	time.Sleep(600 * time.Millisecond)

	onMain(t, func() {
		if o.IsExpanded(1) {
			t.Error("folder 1 spring-expanded despite draggingExited:")

			return
		}

		// Full spring-load: hover over collapsed folder 1 for > 500 ms.
		ctl := objc.Msg(o.View, "dataSource")
		info := newFakeDraggingInfo(pboard)
		_ = objc.Send[uint64](ctl, "outlineView:validateDrop:proposedItem:proposedChildIndex:", o.View, info, objc.Number(1), int64(-1))
	})

	deadline := time.Now().Add(2 * time.Second)
	expanded := false
	for time.Now().Before(deadline) && !expanded {
		time.Sleep(50 * time.Millisecond)
		onMain(t, func() { expanded = o.IsExpanded(1) })
	}

	if !expanded {
		t.Fatal("collapsed folder 1 did not spring-expand after 500 ms hover")
	}
}

func TestOutlineDragStringHandlesPasteboardItem(t *testing.T) {
	onMain(t, func() {
		src := dragTestSource{kids: map[uint64][]uint64{0: {1, 2}}}
		o := NewOutline(src, OutlineOptions{
			DragText: func(id uint64) string {
				if id == 1 {
					return "`p.d.t`"
				}

				return ""
			},
			DragItem: func(id uint64) bool { return id == 2 },
		})

		o.Reload(0)

		if got := DragString(o, 1); got != "`p.d.t`" {
			t.Errorf("DragString(1) = %q, want `p.d.t`", got)
		}

		if got := DragString(o, 2); got != "" {
			t.Errorf("DragString(2) = %q, want empty for private NSPasteboardItem drag", got)
		}
	})
}
