//go:build darwin

package ui

import (
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// vimHintItem binds a visible target rectangle (in flipped content-view
// coordinates, or flipped window coordinates when inWindow is true) to its
// assigned hint label and activation callback.
type vimHintItem struct {
	label    string
	rect     appkit.Rect
	inWindow bool
	run      func()
}

// hintOverlay lazily attaches a transparent, click-through child NSWindow
// above its parent window while Hint Mode is active so hint badges draw above
// NSTitlebarContainerView and toolbar buttons as well as content views.
type hintOverlay struct {
	window        objc.ID
	overlayWin    objc.ID
	view          objc.ID
	contentOrigin appkit.Point
	items         []vimHintItem
	typed         string
}

func newHintOverlay(window objc.ID) *hintOverlay {
	return &hintOverlay{window: window}
}

func (o *hintOverlay) ensureView() {
	if o == nil || o.view != objc.Nil || o.window == objc.Nil {
		return
	}

	o.overlayWin, o.view = appkit.NewHintOverlayWindow(o.window, o.draw)
}

func (o *hintOverlay) show(items []vimHintItem) {
	if o == nil || len(items) == 0 {
		return
	}

	o.items = items
	o.typed = ""
	o.contentOrigin = appkit.ContentOriginInWindow(o.window)
	o.ensureView()

	if o.overlayWin != objc.Nil {
		appkit.ShowHintOverlayWindow(o.window, o.overlayWin, o.view)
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

	if o.overlayWin != objc.Nil || o.view != objc.Nil {
		appkit.HideHintOverlayWindow(o.window, o.overlayWin, o.view)
	}
}

func (o *hintOverlay) teardown() {
	if o == nil {
		return
	}

	o.items = nil
	o.typed = ""

	if o.overlayWin != objc.Nil || o.view != objc.Nil {
		appkit.DestroyHintOverlayWindow(o.window, o.overlayWin, o.view)
		o.overlayWin = objc.Nil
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

		r := it.rect
		if !it.inWindow {
			r.Origin.X += o.contentOrigin.X
			r.Origin.Y += o.contentOrigin.Y
		}

		appkit.DrawHintBadge(r, bounds, strings.ToUpper(it.label), len(o.typed), colors)
	}
}

func (o *hintOverlay) active() bool {
	return o != nil && len(o.items) > 0 && o.overlayWin != objc.Nil && o.view != objc.Nil && !objc.Send[bool](o.view, "isHidden")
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
