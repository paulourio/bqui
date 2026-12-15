//go:build darwin

package ui

import (
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/vimnav"
)

var whichKeyDelay = 250 * time.Millisecond

// whichKeyOverlay renders a non-activating, click-through bottom card showing
// either delayed pending-prefix continuations (~250 ms) or an instant
// pane/buffer-local keymaps sheet (? in panes, <leader>? anywhere).
type whichKeyOverlay struct {
	window           objc.ID
	overlayWin       objc.ID
	view             objc.ID
	title            string
	footer           string
	rows             []appkit.WhichKeyRow
	sheet            bool
	standaloneFilter bool
	gen              uint64
	timer            *time.Timer
	post             func(func())
	onHide           func()
}

func newWhichKeyOverlay(window objc.ID, post func(func()), onHide func()) *whichKeyOverlay {
	return &whichKeyOverlay{window: window, post: orMain(post), onHide: onHide}
}

func (o *whichKeyOverlay) ensureView() {
	if o == nil || o.view != objc.Nil || o.window == objc.Nil {
		return
	}

	o.overlayWin, o.view = appkit.NewHintOverlayWindow(o.window, o.draw)
}

func (o *whichKeyOverlay) stopTimer() {
	if o == nil {
		return
	}

	o.gen++
	if o.timer != nil {
		o.timer.Stop()
		o.timer = nil
	}
}

func (o *whichKeyOverlay) schedulePrefix(prefix string, ctx vimnav.PaneContext, leader string) {
	if o == nil {
		return
	}

	o.stopTimer()

	if prefix == "" || !windowCanShowHints(o.window) {
		if !o.sheet {
			o.hideWindow()
		}

		return
	}

	items := vimnav.WhichKeyItems(prefix, ctx, leader)
	if len(items) == 0 {
		if !o.sheet {
			o.hideWindow()
		}

		return
	}

	if o.sheet {
		o.hideWindow()
	}

	rows := make([]appkit.WhichKeyRow, len(items))
	for i, it := range items {
		rows[i] = appkit.WhichKeyRow{Key: it.Key, Label: it.Label, IsGroup: it.IsGroup}
	}

	title := vimnav.PrefixTitle(prefix, leader)
	myGen := o.gen
	o.timer = time.AfterFunc(whichKeyDelay, func() {
		o.post(func() {
			if o.gen != myGen || !windowCanShowHints(o.window) {
				return
			}

			o.timer = nil
			o.sheet = false
			o.title = title
			o.footer = "type next key · Esc cancel"
			o.rows = rows
			o.present()
		})
	})
}

func (o *whichKeyOverlay) showLocalSheet(ctx vimnav.PaneContext, leader string) bool {
	if o == nil || !windowCanShowHints(o.window) {
		return false
	}

	o.stopTimer()

	entries := vimnav.LocalKeymaps(ctx, leader)
	if len(entries) == 0 {
		o.hide()

		return false
	}

	rows := make([]appkit.WhichKeyRow, len(entries))
	for i, e := range entries {
		rows[i] = appkit.WhichKeyRow{
			Key:   e.DisplayKeys(leader),
			Label: e.Desc,
		}
	}

	o.sheet = true
	o.title = "Keymaps · " + string(ctx)
	o.footer = "Esc / q / ?  Close"
	o.rows = rows
	o.present()

	return true
}

func (o *whichKeyOverlay) present() {
	o.ensureView()
	if o.overlayWin != objc.Nil {
		appkit.ShowHintOverlayWindow(o.window, o.overlayWin, o.view)
	}
}

func (o *whichKeyOverlay) hideWindow() {
	wasStandalone := o.standaloneFilter
	o.rows = nil
	o.title = ""
	o.footer = ""
	o.sheet = false
	o.standaloneFilter = false

	if o.overlayWin != objc.Nil || o.view != objc.Nil {
		appkit.HideHintOverlayWindow(o.window, o.overlayWin, o.view)
	}

	if wasStandalone && o.onHide != nil {
		o.onHide()
	}
}

func (o *whichKeyOverlay) hide() {
	if o == nil {
		return
	}

	o.stopTimer()
	o.hideWindow()
}

func (o *whichKeyOverlay) teardown() {
	if o == nil {
		return
	}

	o.stopTimer()
	o.rows = nil
	o.title = ""
	o.footer = ""
	o.sheet = false
	o.standaloneFilter = false

	if o.overlayWin != objc.Nil || o.view != objc.Nil {
		appkit.DestroyHintOverlayWindow(o.window, o.overlayWin, o.view)
		o.overlayWin = objc.Nil
		o.view = objc.Nil
	}
}

func (o *whichKeyOverlay) draw(bounds appkit.Rect) {
	if o == nil || len(o.rows) == 0 {
		return
	}

	appkit.DrawWhichKeyCard(bounds, o.title, o.footer, o.rows)
}

func (o *whichKeyOverlay) active() bool {
	return o != nil && len(o.rows) > 0 && o.overlayWin != objc.Nil && o.view != objc.Nil && !objc.Send[bool](o.view, "isHidden")
}

func (o *whichKeyOverlay) sheetActive() bool {
	return o.active() && o.sheet
}
