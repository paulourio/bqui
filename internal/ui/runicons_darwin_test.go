//go:build darwin

package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// waitShown polls read on the main thread until the icons on screen are
// the icons wanted, for at most 5 s, and fails with both otherwise.
func waitShown(t *testing.T, what string, read func() (shown, want []string)) {
	t.Helper()

	var shown, want []string

	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		onMain(t, func() { shown, want = read() })

		if len(want) > 0 && slices.Equal(shown, want) {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("%s: the rows show %q, want %q", what, shown, want)
		}
	}
}

// sidebarIcon is the icon the unified sidebar shows on the row of the
// saved query at path, and the icon its status asks for.
func sidebarIcon(s *Shell, path string) (shown, want []string) {
	id, ok := s.SidebarRowForPath(path)
	if !ok {
		return []string{"no row"}, []string{"a row"}
	}

	sym, _ := s.SidebarOutline().ShownSymbol(id)
	st, _ := s.queryStatus().State(path)

	return []string{sym}, []string{queryStateSymbol(st)}
}

// wantIcon reads the sidebar row of path in s and wants symbol there.
func wantIcon(s *Shell, path, symbol string) func() (shown, want []string) {
	return func() ([]string, []string) {
		shown, status := sidebarIcon(s, path)
		if shown[0] != "no row" && !slices.Equal(status, []string{symbol}) {
			return shown, []string{symbol + " (status " + status[0] + ")"}
		}

		return shown, status
	}
}

// The sidebar's row of a saved query follows the query's runs, in every
// window: running, done, failed until the query is opened, and
// cancelled.
func TestSidebarQueryIconFollowsRuns(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1", "SELECT 2")
	q, other, hold := qs[0], qs[1].Path, make(chan struct{})

	onMain(t, func() {
		s.opts.Queries.(*app.FakeBackend).QueryHold = hold
		s.Workbooks.rebuild()
		s.unified.Refresh()
	})
	waitShown(t, "before a run", wantIcon(s, q.Path, "doc.text"))

	var w *Shell

	onMain(t, func() { w = s.NewWindow() })

	if w == nil {
		t.Fatal("no second window")
	}

	defer onMain(t, func() { objc.Msg(w.Window, "close") })

	var run *app.Run

	onMain(t, func() {
		w.Workbooks.rebuild()
		w.unified.Refresh()
		s.RunSQL("SELECT 1")
		run = s.Results.Current()
		s.OpenLibraryQuery(other)
	})

	waitShown(t, "running", wantIcon(s, q.Path, "circle.dotted"))
	waitShown(t, "running, in another window", wantIcon(w, q.Path, "circle.dotted"))

	close(hold)
	waitDone(t, run)
	waitShown(t, "done", wantIcon(s, q.Path, "checkmark.circle"))
	waitShown(t, "done, in another window", wantIcon(w, q.Path, "checkmark.circle"))

	onMain(t, func() {
		s.OpenLibraryQuery(q.Path)
		s.RunSQL("SELEC 1")
		run = s.Results.Current()
		s.OpenLibraryQuery(other)
	})
	waitDone(t, run)
	waitShown(t, "failed", wantIcon(s, q.Path, "xmark.octagon"))

	onMain(t, func() { s.OpenLibraryQuery(q.Path) })
	waitShown(t, "opened after it failed", wantIcon(s, q.Path, "doc.text"))

	hold2 := make(chan struct{})
	defer close(hold2)

	onMain(t, func() {
		s.opts.Queries.(*app.FakeBackend).QueryHold = hold2
		s.RunSQL("SELECT 1")
		run = s.Results.Current()
		s.OpenLibraryQuery(other)
	})
	waitShown(t, "running again", wantIcon(s, q.Path, "circle.dotted"))

	onMain(t, func() { run.Cancel() })
	waitDone(t, run)
	waitShown(t, "cancelled", wantIcon(s, q.Path, "slash.circle"))
}
