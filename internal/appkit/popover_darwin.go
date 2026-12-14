//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// NSRectEdge values for Popover.Show: the bottom and top edges, the only
// ones bqui opens popovers on.
const (
	EdgeMinY uint64 = 1
	EdgeMaxY uint64 = 3 // top edge in non-flipped window coords (opens above)
)

const (
	popoverBehaviorTransient int64 = 1
)

// Popover wraps an NSPopover backed by a Go-built content view. Main thread
// only. Call Release when the owning window closes so AppKit releases the
// popover and its delegate cleanly.
type Popover struct {
	id objc.ID
	vc objc.ID
}

var (
	popoverDelegates     objc.Registry[func()]
	popoverDelegateClass = objc.LazyClass("BQUIPopoverDelegate", "NSObject", []string{"NSPopoverDelegate"}, func() []objc.Method {
		return []objc.Method{
			{Sel: "popoverDidClose:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				if fn, ok := popoverDelegates.Get(self); ok && fn != nil {
					fn()
				}
			}},
		}
	})
)

// NewPopover creates a transient NSPopover presenting content at (width, height).
// onClose (optional) runs when the popover closes.
func NewPopover(content objc.ID, width, height float64, onClose func()) *Popover {
	vc := objc.Msg(objc.Msg(objc.Cls("NSViewController"), "alloc"), "init")
	objc.Msg(vc, "setView:", content)

	pop := objc.Msg(objc.Msg(objc.Cls("NSPopover"), "alloc"), "init")
	objc.Msg(pop, "setContentViewController:", vc)
	objc.Msg(pop, "setContentSize:", Size{Width: width, Height: height})
	objc.Msg(pop, "setBehavior:", popoverBehaviorTransient)

	if onClose != nil {
		del := objc.Msg(objc.Msg(popoverDelegateClass(), "alloc"), "init")
		popoverDelegates.Bind(del, onClose)
		objc.Msg(pop, "setDelegate:", objc.Own(pop, del))
	}

	return &Popover{id: pop, vc: vc}
}

// ID returns the underlying NSPopover handle.
func (p *Popover) ID() objc.ID {
	if p == nil {
		return objc.Nil
	}

	return p.id
}

// SetAnimates toggles popover open/close animation (disabled in smoke/tests).
func (p *Popover) SetAnimates(on bool) {
	if p != nil && p.id != objc.Nil {
		objc.Msg(p.id, "setAnimates:", on)
	}
}

// SetSize resizes the popover's content area.
func (p *Popover) SetSize(width, height float64) {
	if p != nil && p.id != objc.Nil {
		objc.Msg(p.id, "setContentSize:", Size{Width: width, Height: height})
	}
}

// Shown reports whether the popover is currently visible.
func (p *Popover) Shown() bool {
	return p != nil && p.id != objc.Nil && objc.Send[bool](p.id, "isShown")
}

// Show displays the popover anchored to anchor on preferredEdge (e.g. EdgeMaxY
// to open above a status bar view).
func (p *Popover) Show(anchor objc.ID, preferredEdge uint64) {
	if p == nil || p.id == objc.Nil || anchor == objc.Nil {
		return
	}

	p.ShowAt(ViewBounds(anchor), anchor, preferredEdge)
}

// ShowAt displays the popover anchored to rect within anchor's coordinate
// system on preferredEdge.
func (p *Popover) ShowAt(rect Rect, anchor objc.ID, preferredEdge uint64) {
	if p == nil || p.id == objc.Nil || anchor == objc.Nil {
		return
	}

	if objc.Msg(anchor, "window") == objc.Nil {
		return
	}

	objc.Msg(p.id, "showRelativeToRect:ofView:preferredEdge:", rect, anchor, preferredEdge)
}

// Close closes the popover if shown.
func (p *Popover) Close() {
	if p != nil && p.id != objc.Nil && p.Shown() {
		objc.Msg(p.id, "close")
	}
}

// Toggle closes the popover if shown, otherwise opens it above anchor.
func (p *Popover) Toggle(anchor objc.ID, preferredEdge uint64) {
	if p.Shown() {
		p.Close()

		return
	}

	p.Show(anchor, preferredEdge)
}

// Release closes the popover and releases the underlying AppKit objects.
func (p *Popover) Release() {
	if p == nil || p.id == objc.Nil {
		return
	}

	p.Close()
	objc.Msg(p.id, "setDelegate:", objc.Nil)
	objc.Msg(p.id, "setContentViewController:", objc.Nil)
	objc.Release(p.id)
	objc.Release(p.vc)
	p.id, p.vc = objc.Nil, objc.Nil
}
