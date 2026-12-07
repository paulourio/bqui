//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// The listing is redrawn while hidden when Script is picked again after a
// statement picked from it; folding the tree then lays the pane out. Before
// hidden outlines reloaded in full, the fold messaged a freed cell view
// (a crash under NSZombieEnabled, a random one without it).
func TestListingRedrawWhileHidden(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	onMain(t, func() { objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil) })

	var run *app.Run

	onMain(t, func() { s.RunSQL(pickTestScript); run = s.Results.Current() })
	<-run.Done()
	waitMain(t, "the end pick", func() bool { return s.JobList().Picked() == 3 })

	pick := func(what string, fn func(), done func() bool) {
		onMain(t, fn)
		waitMain(t, what, done)
		time.Sleep(200 * time.Millisecond) // let layout run
	}

	pick("the script", func() { s.JobList().Outline().Select(s.JobList().Item(-1)) }, func() bool { return s.Script.Shown() })
	pick("statement 3 from the listing", func() { s.Script.Plan.Outline.Select(s.Script.Plan.Item(2)) },
		func() bool { return s.JobList().Picked() == 2 })
	pick("the script again", func() { s.JobList().Outline().Select(s.JobList().Item(-1)) }, func() bool { return s.Script.Shown() })

	onMain(t, func() { objc.Msg(s.JobList().FoldButton(), "performClick:", objc.Nil) })
	time.Sleep(200 * time.Millisecond)
	onMain(t, func() {
		objc.Msg(s.JobList().UnfoldButton(), "performClick:", objc.Nil)

		if n := s.Script.Plan.Rows(); n != 4 {
			t.Errorf("listing rows after the fold: %d", n)
		}
	})
}
