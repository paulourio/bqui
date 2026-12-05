//go:build darwin

package appkit

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// SetWindowDocument draws an italic title and keeps it italic across a
// subtitle change (AppKit restyles the title field then), a key change
// and a resize; an upright title is the control.
func TestSetWindowDocumentItalicTitle(t *testing.T) {
	var w, other toggleWindow

	onMain(t, func() {
		w = newToggleWindow("Italic Title", true)
		other = newToggleWindow("Italic Other", true)
		objc.Msg(w.win, "makeKeyAndOrderFront:", objc.Nil)
	})

	defer onMain(t, func() {
		objc.Msg(w.win, "close")
		objc.Msg(other.win, "close")
	})

	check := func(stage string, want bool) {
		t.Helper()

		time.Sleep(200 * time.Millisecond) // the next run-loop turns

		var italic, found bool

		onMain(t, func() { italic, found = TitleItalic(w.win) })

		if !found || italic != want {
			t.Errorf("%s: title found %v italic %v, want italic %v", stage, found, italic, want)
		}
	}

	onMain(t, func() { SetWindowDocument(w.win, "Copy of job_1", "wb", false, true) })
	check("draft", true)

	onMain(t, func() { SetWindowDocument(w.win, "Copy of job_1", "wb-2", false, true) })
	check("subtitle change", true)

	onMain(t, func() { objc.Msg(other.win, "makeKeyAndOrderFront:", objc.Nil) })
	onMain(t, func() { objc.Msg(w.win, "makeKeyAndOrderFront:", objc.Nil) })
	check("key change", true)

	onMain(t, func() { objc.Msg(w.win, "setFrame:display:", MakeRect(80, 80, 1000, 560), true) })
	check("resize", true)

	onMain(t, func() { SetWindowDocument(w.win, "Copy of job_1", "wb-2", false, false) })
	check("kept", false)

	onMain(t, func() { SetWindowDocument(w.win, "Untitled-1", "wb", true, false) })
	check("another query", false)
}
