//go:build darwin

package ui

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/editor"
)

// TestCatalogSearchDoneAsksAgain drives the shipped page: a table completion
// after "FROM " (an empty prefix, which bqls answers incomplete) and then a
// finished live catalog search (catalogSearchDone, as the bridge sends it
// for bqpls/catalogSearch) has the page ask bqls once more. A second notice
// for the same place asks nothing, nor does one after the text changed (the
// controls).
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
	// settled waits until every completion request has its reply and the
	// page has handled it: a probe's round trip goes through the same
	// queue to the page, after the replies.
	settled := func() int64 {
		if !waitFor(10*time.Second, func() bool { n := requests(); return n > 0 && replies() >= n }) {
			t.Fatalf("completion: %d requests, %d replies", requests(), replies())
		}

		if _, err := s.Editor.ProbeKeys(5 * time.Second); err != nil {
			t.Fatal(err)
		}

		return requests()
	}
	done := func() (asked bool, why string) {
		raw, err := s.Editor.ProbeCatalogSearchDone(5 * time.Second)
		if err != nil {
			t.Fatal(err)
		}

		var r struct {
			Asked bool   `json:"asked"`
			Why   string `json:"why"`
		}

		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}

		return r.Asked, r.Why
	}

	if err := s.Editor.Bridge.SendApp("insertText", map[string]string{"text": "SELECT 1 FROM "}); err != nil {
		t.Fatal(err)
	}

	// Focus the page only: the window's native focus on the web view
	// leaks it after the window closes (docs/ROADMAP.md), and the page's
	// logic needs only Monaco's own focus.
	pageAction := func(id string) {
		if err := s.Editor.Bridge.SendApp("runAction", map[string]string{"id": id}); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.Editor.Bridge.SendApp("focus", nil); err != nil {
		t.Fatal(err)
	}

	pageAction("editor.action.triggerSuggest")

	before := settled()

	if asked, why := done(); !asked {
		t.Fatalf("a finished live search did not ask again: %s", why)
	}

	if !waitFor(5*time.Second, func() bool { return requests() > before }) {
		t.Fatalf("the page said it asked again, but bqls got no request (%d)", requests())
	}

	settled()

	if asked, why := done(); asked || why != "already asked again here" {
		t.Errorf("a second notice for the same place: asked %v (%s)", asked, why)
	}

	// The text changes after the last request: its place is gone. The
	// page's change report says the model has the new version.
	changes := s.Editor.Changes()

	if err := s.Editor.Bridge.SendApp("appendText", map[string]string{"text": "\n"}); err != nil {
		t.Fatal(err)
	}

	if !waitFor(5*time.Second, func() bool { return s.Editor.Changes() > changes }) {
		t.Fatal("the page reported no change after appendText")
	}

	if asked, why := done(); asked || why != "the cursor or text moved" {
		t.Errorf("a notice after the text changed: asked %v (%s)", asked, why)
	}

	// Close the list and let every request finish before the window
	// closes, so its web view is freed.
	pageAction("hideSuggestWidget")
	settled()
}
