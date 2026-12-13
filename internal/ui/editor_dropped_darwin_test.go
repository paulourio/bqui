//go:build darwin

package ui

import (
	"strings"
	"testing"
	"time"
)

// A page message the web view drops over its size limit may have been an
// edit report, leaving Go's (and bqls') copy of the text behind the page.
// The pane then asks the page for the whole text again, which arrives as
// a full report, and says so in the status bar. A dropped message used to
// be lost silently.
func TestEditorDroppedMessageAsksForTheWholeText(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor page not ready")
	}

	// An edit makes the page report the document; Go's copy then holds it.
	onMain(t, func() { s.Editor.AppendText("\n-- edited") })

	if !waitFor(10*time.Second, func() bool {
		var doc string

		onMain(t, func() { doc = s.Editor.mirror.Doc() })

		return doc != ""
	}) {
		t.Fatal("the editor mirror holds no document")
	}

	var full int

	onMain(t, func() {
		full = s.Editor.SyncStats().Full
		s.Editor.messageDropped(70 << 20)

		if msg := s.Bar.Message().Text; !strings.Contains(msg, "too large to read") {
			t.Errorf("status bar %q, want the dropped-message note", msg)
		}
	})

	if !waitFor(10*time.Second, func() bool {
		var now int

		onMain(t, func() { now = s.Editor.SyncStats().Full })

		return now > full
	}) {
		t.Error("no full text report after a dropped message")
	}
}

// When the page never answers a request for the whole text (a document
// over the web view's message limit), the pane gives up: the flushes it
// held (Save, quit, Run Again) run with the text Go has, and a note says
// the text is out of step. They used to wait for their callers' timeouts,
// with "being read again" shown for good.
func TestEditorResyncGivesUp(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	onMain(t, func() {
		ran := false

		s.Editor.resync.Request("never-answered", time.Now())

		if !s.Editor.resync.Hold(func() { ran = true }) {
			t.Error("the gate held no flush")

			return
		}

		s.Editor.resyncGaveUp("never-answered")

		if !ran || s.Editor.resync.Pending() {
			t.Errorf("after giving up: held flush ran %v, request pending %v; want true, false", ran, s.Editor.resync.Pending())
		}

		if msg := s.Bar.Message().Text; msg != resyncGaveUpNote {
			t.Errorf("status bar %q, want the out-of-step note", msg)
		}
	})
}
