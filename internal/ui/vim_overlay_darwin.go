//go:build darwin

package ui

import (
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// vimHintItem binds a visible target rectangle in flipped content-view
// coordinates to its assigned hint label and activation callback.
type vimHintItem struct {
	label string
	rect  appkit.Rect
	run   func()
}

// hintOverlay lazily attaches a click-through BQUIHintOverlayView to a
// window's contentView only while Hint Mode is active.
type hintOverlay struct {
	window objc.ID
	view   objc.ID
	items  []vimHintItem
	typed  string
}

func newHintOverlay(window objc.ID) *hintOverlay {
	return &hintOverlay{window: window}
}

func (o *hintOverlay) ensureView() {
	if o == nil || o.view != objc.Nil || o.window == objc.Nil {
		return
	}

	cv := objc.Msg(o.window, "contentView")
	if cv == objc.Nil {
		return
	}

	o.view = appkit.NewHintOverlay(o.draw)
	appkit.AddFilling(cv, o.view, 0)
	appkit.SetHidden(o.view, true)
}

func (o *hintOverlay) show(items []vimHintItem) {
	if o == nil || len(items) == 0 {
		return
	}

	o.items = items
	o.typed = ""
	o.ensureView()

	if o.view != objc.Nil {
		appkit.SetHidden(o.view, false)
		appkit.SetNeedsDisplay(o.view)
	}
}

func (o *hintOverlay) update(typed string) {
	if o == nil {
		return
	}

	o.typed = typed

	if o.view != objc.Nil {
		appkit.SetNeedsDisplay(o.view)
	}
}

func (o *hintOverlay) hide() {
	if o == nil {
		return
	}

	o.items = nil
	o.typed = ""

	if o.view != objc.Nil {
		appkit.SetHidden(o.view, true)
		appkit.SetNeedsDisplay(o.view)
	}
}

func (o *hintOverlay) teardown() {
	if o == nil {
		return
	}

	o.hide()

	if o.view != objc.Nil {
		objc.Msg(o.view, "removeFromSuperview")
		o.view = objc.Nil
	}
}

func (o *hintOverlay) draw(bounds appkit.Rect) {
	if o == nil || len(o.items) == 0 {
		return
	}

	prefix := strings.ToLower(o.typed)
	colors := appkit.HintBadgeColors{
		BG:     appkit.SystemColor("controlBackgroundColor"),
		Border: appkit.SystemColor("controlAccentColor"),
		FG:     appkit.SystemColor("labelColor"),
		FGDim:  appkit.SystemColor("tertiaryLabelColor"),
	}

	for _, it := range o.items {
		if prefix != "" && !strings.HasPrefix(strings.ToLower(it.label), prefix) {
			continue
		}

		appkit.DrawHintBadge(it.rect, bounds, strings.ToUpper(it.label), len(o.typed), colors)
	}
}

func (o *hintOverlay) active() bool {
	return o != nil && len(o.items) > 0 && o.view != objc.Nil && !objc.Send[bool](o.view, "isHidden")
}

func (o *hintOverlay) count() int {
	if o == nil {
		return 0
	}

	return len(o.items)
}

func (o *hintOverlay) viewID() objc.ID {
	if o == nil {
		return objc.Nil
	}

	return o.view
}
