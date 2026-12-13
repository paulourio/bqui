//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/objc"
)

// ⌘I runs from the menu of the window that was main last; while another
// window's Telescope panel is key, it inserts that Telescope's selection
// into that window's editor. It used to look only at its own window's
// Telescope and insert the explorer's selection instead.
func TestInsertReferenceUsesAnotherWindowsKeyTelescope(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "")
	defer onMain(t, w1.Close)

	var w2 *Shell

	defer onMain(t, func() {
		if w2 != nil {
			w2.Close()
		}
	})

	onMain(t, func() { w2 = w1.NewWindow() })

	if w2 == nil {
		t.Fatal("NewWindow returned nil")
	}

	if !w2.Editor.WaitReady(20 * time.Second) {
		t.Fatal("window 2's editor page not ready")
	}

	table := picker.Hit{
		Key:    picker.Key{Source: picker.Catalog, Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "t"},
		Title:  "t",
		Place:  "p.d",
		Object: catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "t"},
	}

	onMain(t, func() {
		w2.openPicker()
		if w2.searchWin == nil {
			t.Error("Telescope did not open") // no t.Fatal inside onMain

			return
		}

		w2.searchWin.rows, w2.searchWin.index = []picker.Hit{table}, 0
		objc.Msg(w2.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(w2.searchWin.window, "makeKeyAndOrderFront:", objc.Nil)
	})

	if t.Failed() {
		return
	}

	key := func() bool {
		var ok bool

		onMain(t, func() { ok = w2.searchWin != nil && w2.searchWin.isKey() })

		return ok
	}

	if !waitFor(5*time.Second, key) {
		t.Skip("the Telescope panel cannot become key in this process")
	}

	onMain(t, func() {
		if _, ok := w1.telescopeKey(); !ok {
			t.Error("window 1 does not see window 2's key Telescope")
		}

		w1.InsertReference()
	})

	want := "SELECT *\n  FROM `p.d.t`" //nolint:unqueryvet // the query Insert Reference writes

	if !waitFor(10*time.Second, func() bool {
		var text string

		onMain(t, func() { text = w2.Workspace.Tab().SQL })

		return text == want
	}) {
		var text string

		onMain(t, func() { text = w2.Workspace.Tab().SQL })
		t.Errorf("window 2's editor text %q, want %q", text, want)
	}
}
