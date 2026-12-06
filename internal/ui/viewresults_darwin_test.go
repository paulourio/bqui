//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// View Results on a statement without rows puts the focus on its
// statement summary; on a query, in its grid.
func TestViewResultsFocus(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var script *app.Run

	onMain(t, func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.RunSQL(pickTestScript)
		script = s.Results.Current()
	})

	waitMain(t, "the end pick", func() bool { return s.HeldRun() == script && s.JobList().Picked() == 3 })
	onMain(t, func() { s.JobList().Outline().Select(s.JobList().Item(-1)) })
	waitMain(t, "the listing", func() bool { return s.Listing().Shown() })

	onMain(t, func() { s.viewStatementResults(1) })
	waitMain(t, "statement 2's summary", func() bool { return s.Results.Summary().Visible })

	onMain(t, func() {
		fr := objc.Msg(s.Window, "firstResponder")
		cls := ""
		if fr != objc.Nil {
			cls = objc.GoString(objc.Msg(objc.Msg(fr, "className"), "description"))
		}

		if got := s.Results.Focused(s.Window); got != "summary" {
			t.Errorf("focus %q (first responder %s), want the summary", got, cls)
		}
	})
}
