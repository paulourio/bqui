//go:build darwin

package ui

import (
	"sync/atomic"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// copyImage puts an image on the pasteboard, as PNG and TIFF: draw
// paints size points of v, in v's appearance, at its window's backing
// scale (lowered to fit appkit.MaxImagePixels). The drawing runs on the
// main thread; the encoding, proportional to the pixels, runs in a
// goroutine, and the result lands through post (the window's dispatch)
// unless a newer copy (of text or an image) started meanwhile: there is
// one pasteboard. what names the image in the messages notify shows.
// Main thread only.
func copyImage(post func(func()), notify, notifyError func(string), what string, v objc.ID, size appkit.Size, draw func()) {
	if notify == nil {
		notify = func(string) {}
	}

	if notifyError == nil {
		notifyError = notify
	}

	backing := backingScale(v)

	scale, refusal := imageCopyPlan(what, size.Width, size.Height, backing)
	if refusal != "" {
		notifyError(refusal)

		return
	}

	var img objc.ID

	appkit.DrawAs(v, func() { img = appkit.RenderImage(size, scale, draw) })

	if img == objc.Nil {
		notifyError("Nothing copied: the " + what + " could not be drawn.")

		return
	}

	// Replace any copy still running, as a newer text copy replaces this.
	copySeq++
	seq := copySeq

	if copyCancel != nil {
		copyCancel()
		copyCancel = nil
	}

	msg := imageCopiedMessage(what, size.Width, size.Height, scale, backing)

	go func() {
		paste, err := appkit.NewPasteImage(img)
		// This goroutine has no autorelease pool; the image's dealloc may
		// autorelease.
		objc.WithPool(func() { objc.Release(img) })

		var landed atomic.Bool

		post(func() {
			landed.Store(true)

			switch {
			case err != nil:
				notifyError("Nothing copied: " + err.Error())
			case seq != copySeq:
				paste.Drop()
			default:
				paste.Copy()
				notify(msg)
			}
		})
		objc.Main(func() { // app-wide: frees the image of a window that closed before the landing
			if !landed.Load() {
				paste.Drop()
			}
		})
	}()
}
