//go:build darwin

package ui

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// closedViewDeadline is how soon a closed editor's web view must go. On a
// Mac with Apple Intelligence, Writing Tools holds it until
// webkit.WebView.Close gives Writing Tools another selection, 0.5 s after
// the close; elsewhere it goes at once.
const closedViewDeadline = 1500 * time.Millisecond

// TestClosedEditorWithSelectionGoes closes an editor window whose text is
// selected, as a user does (the window closes, then its Shell), and
// checks that the editor's web view is freed within closedViewDeadline.
// Writing Tools holds such a view on the test Mini, so there the test
// fails without the release in webkit.WebView.Close; the guests have no
// Writing Tools, and there the view goes at once.
func TestClosedEditorWithSelectionGoes(t *testing.T) {
	text := "SELECT\n" + strings.Repeat("  a_column_with_a_long_name,\n", 6) + "  1\nFROM `p.d.t`;"
	s, _, _ := newLibraryShell(t, text)

	waitMain(t, "the editor page", func() bool { return s.Editor.Web.ProcessID() != 0 })

	var gone atomic.Bool

	onMain(t, func() {
		objc.Tie(s.Editor.Web.View, func() { gone.Store(true) })
		s.Editor.Action("editor.action.selectAll")
	})

	// Writing Tools takes a selection after a short delay.
	time.Sleep(time.Second)

	var shown bool

	onMain(t, func() {
		shown = writingToolsShown()
		s.closing = true
		objc.Msg(s.Window, "close")

		if !s.closed {
			s.Close()
		}
	})

	t0 := time.Now()
	for !gone.Load() && time.Since(t0) < closedViewDeadline {
		time.Sleep(10 * time.Millisecond)
	}

	if !gone.Load() {
		t.Fatalf("the closed editor's web view is alive %v after the close (Writing Tools shown: %v)", closedViewDeadline, shown)
	}

	t.Logf("web view freed %v after the close (Writing Tools shown: %v)", time.Since(t0).Round(time.Millisecond), shown)
}

// writingToolsShown reports whether Writing Tools' affordance window
// exists. Main thread.
func writingToolsShown() bool {
	for _, w := range nsAppWindows() {
		if objc.GoString(objc.Msg(w, "className")) == "WTAffordanceWindow" {
			return true
		}
	}

	return false
}
