//go:build darwin

package ui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// swapCycles bounds TestSwapsInOneTurnLogNoConsoleError: each failing
// cycle logs one console error, well under maxConsoleLines.
const swapCycles = 5

// editorProbe is the part of the page's optionsProbe reply these checks read.
type editorProbe struct {
	URI       string `json:"uri"`
	TextFocus bool   `json:"textFocus"`
}

func probeEditor(t *testing.T, s *Shell) editorProbe {
	t.Helper()

	raw, err := s.Editor.ProbeOptions(10 * time.Second)
	if err != nil {
		t.Fatal(err)
	}

	var p editorProbe
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("options probe %s: %v", raw, err)
	}

	return p
}

// focusEditor focuses the editor and waits until Monaco itself reports
// text focus, which its word highlighter needs to clear its shared query.
// The page focuses Monaco only after Go confirms the web view is the key
// window's first responder, so a window that cannot become key skips the
// test.
func focusEditor(t *testing.T, s *Shell) {
	t.Helper()

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	})

	key := func() bool {
		var ok bool

		onMain(t, func() { ok = objc.Send[bool](s.Window, "isKeyWindow") })

		return ok
	}

	if !waitFor(5*time.Second, key) {
		t.Skip("the window cannot become key in this process: focus requests are not answered")
	}

	onMain(t, s.Editor.Focus)

	deadline := time.Now().Add(5 * time.Second)
	for !probeEditor(t, s).TextFocus {
		if time.Now().After(deadline) {
			t.Fatal("precondition: Monaco has no text focus")
		}

		time.Sleep(20 * time.Millisecond)
	}
}

// TestSwapsInOneTurnLogNoConsoleError renames the open query and creates
// a new, empty one in the same main-loop turn while Monaco has text
// focus: two editor model swaps. Delivered in one page task, the second
// swap clears Monaco's shared WordHighlighter.query under the first
// swap's pending occurrence request, which logs "Unexpected error during
// occurrence request".
func TestSwapsInOneTurnLogNoConsoleError(t *testing.T) {
	s, lib, qs := newLibraryShell(t, "SELECT alpha FROM t WHERE alpha > 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor page not ready")
	}

	q := qs[0]

	for i := range swapCycles {
		onMain(t, func() { s.OpenLibraryQuery(q.Path) })
		focusEditor(t, s)

		errs, _ := s.Editor.Diagnostics()
		n0 := len(errs)
		name := fmt.Sprintf("renamed %d", i)

		var created store.Query

		onMain(t, func() {
			s.MoveQuery(q, q.Workbook, name)
			s.NewQuery()

			created, _ = s.Workspace.CurrentQuery()
		})

		// The probe's reply follows every message the page sent while
		// handling the swaps, console errors included.
		p := probeEditor(t, s)
		if !strings.HasSuffix(p.URI, strings.ToLower(created.Path)) {
			t.Fatalf("cycle %d: editor shows %s, want the new query %s", i, p.URI, created.Path)
		}

		if !p.TextFocus {
			t.Fatalf("cycle %d: Monaco lost text focus across the swaps", i)
		}

		// Only the occurrence error fails the test. Other console errors,
		// such as bqpls's "document not open" for a code action request
		// (an open race, see ROADMAP Known issues), are logged, so this
		// test stays about the swaps.
		errs, _ = s.Editor.Diagnostics()
		for _, e := range errs[n0:] {
			if strings.Contains(e, "occurrence request") {
				t.Fatalf("cycle %d: occurrence error after rename + new query in one turn: %q", i, e)
			}

			t.Logf("cycle %d: other console error: %.200q", i, e)
		}

		q = findQuery(t, lib, q.Workbook, name)
	}
}

func findQuery(t *testing.T, lib *store.Library, workbook, name string) store.Query {
	t.Helper()

	qs, _, err := lib.Queries(workbook)
	if err != nil {
		t.Fatal(err)
	}

	for _, q := range qs {
		if q.Name == name {
			return q
		}
	}

	t.Fatalf("no query %q in %s", name, workbook)

	return store.Query{}
}
