//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/editor"
)

// TestCatalogSearchDoneAsksAgain drives the shipped page: a table completion
// after "FROM " (an empty prefix, which bqls answers incomplete) and then a
// finished live catalog search (the app's catalogSearchDone, as the bridge
// sends it for bqpls/catalogSearch) has the page ask bqls once more. A
// second notice for the same place asks nothing, nor does one after the
// text changed (the controls).
func TestCatalogSearchDoneAsksAgain(t *testing.T) {
	s, _, queries := newLibraryShell(t, "")
	if !s.Editor.WaitReady(20*time.Second) || !waitFor(5*time.Second, func() bool {
		return editor.SamePath(s.Editor.ActiveURI(), queries[0].Path)
	}) {
		t.Fatal("editor did not open the query")
	}

	requests := func() int64 { return s.Editor.Bridge.Stats().PageByMethod["textDocument/completion"].N }
	replies := func() int64 {
		return s.Editor.Bridge.Stats().ServerByMethod["response:textDocument/completion"].N
	}
	done := func() {
		if err := s.Editor.Bridge.SendApp("catalogSearchDone", map[string]string{"uri": s.Editor.ActiveURI()}); err != nil {
			t.Fatal(err)
		}
	}
	// settled waits for every completion request to have its reply, then a
	// little longer for the page to note it.
	settled := func() int64 {
		var n int64

		if !waitFor(10*time.Second, func() bool { n = requests(); return n > 0 && replies() >= n }) {
			t.Fatalf("completion: %d requests, %d replies", requests(), replies())
		}

		time.Sleep(300 * time.Millisecond)

		return requests()
	}

	if err := s.Editor.Bridge.SendApp("insertText", map[string]string{"text": "SELECT 1 FROM "}); err != nil {
		t.Fatal(err)
	}

	s.Editor.Action("editor.action.triggerSuggest")

	before := settled()

	done()

	if !waitFor(5*time.Second, func() bool { return requests() > before }) {
		t.Fatalf("a finished live search asked nothing again (%d requests)", requests())
	}

	again := settled()

	done()
	time.Sleep(time.Second)

	if n := requests(); n != again {
		t.Errorf("a second notice for the same place asked again: %d requests, want %d", n, again)
	}

	// The text changes after the last request: its place is gone.
	if err := s.Editor.Bridge.SendApp("appendText", map[string]string{"text": "\n"}); err != nil {
		t.Fatal(err)
	}

	time.Sleep(500 * time.Millisecond)

	moved := requests()

	done()
	time.Sleep(time.Second)

	if n := requests(); n != moved {
		t.Errorf("a notice after the text changed asked again: %d requests, want %d", n, moved)
	}
}
