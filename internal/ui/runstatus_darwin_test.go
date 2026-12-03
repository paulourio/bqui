//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// While the shown run is going, the status bar shows the Results pane's
// status text, slot time included once the job reports it, and a click on
// it shows Results; once the run is done the segment hides.
func TestRunStatusInStatusBar(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var r *app.Run

	onMain(t, func() {
		if got := s.Bar.RunText(); got != "" || !objc.Send[bool](s.Bar.RunView(), "isHidden") {
			t.Errorf("control: status bar run text %q before a run", got)
		}

		s.RunSQL("SELECT order_id FROM orders LIMIT 100")
		r = s.Results.Current()

		if got, res := s.Bar.RunText(), s.Results.StatusText(); !strings.HasPrefix(got, "Running…") || got != res {
			t.Errorf("running: status bar %q, Results %q", got, res)
		}
	})

	var bar, res, json string

	// The fake job reports slot time after its first stage, while running.
	waitMain(t, "slot time in the running status", func() bool {
		snap, _ := s.Results.Snapshot()
		bar, res, json = s.Bar.RunText(), s.Results.StatusText(), s.JSON.StatusText()

		return snap.State == app.RunRunning && snap.SlotMs > 0
	})

	if !strings.HasPrefix(bar, "Running…") || !strings.Contains(bar, app.SlotSecondUnit) || bar != res || bar != json {
		t.Errorf("running with slot time: status bar %q, Results %q, JSON %q", bar, res, json)
	}

	onMain(t, func() {
		s.SelectTab(TabHistory)
		s.Bar.RunClicked()

		if got := s.tabs.Selected(); got != TabResults {
			t.Errorf("a click on the run status left tab %d, want Results", got)
		}
	})

	waitDone(t, r)
	waitMain(t, "done", func() bool { snap, _ := s.Results.Snapshot(); return snap.State == app.RunDone })

	onMain(t, func() {
		if got := s.Bar.RunText(); got != "" || !objc.Send[bool](s.Bar.RunView(), "isHidden") {
			t.Errorf("done: status bar run text %q", got)
		}
	})
}

// While a run has no rows, Results and JSON both center its status; once
// it is done, JSON shows the rows alone and Results its status line.
func TestRunStatusInResultsAndJSON(t *testing.T) {
	hold := make(chan struct{})
	s, _, _ := newPanesShell(t, &app.FakeBackend{QueryHold: hold})

	var r *app.Run

	onMain(t, func() {
		if got := s.JSON.StatusText(); got != "" {
			t.Errorf("control: JSON status %q before a run", got)
		}

		s.RunSQL("SELECT order_id FROM orders LIMIT 100")
		r = s.Results.Current()

		res, json := s.Results.StatusText(), s.JSON.StatusText()
		if !strings.HasPrefix(res, "Running…") || json != res {
			t.Errorf("running: Results %q, JSON %q", res, json)
		}

		hidden := func(v objc.ID) bool { return objc.Send[bool](v, "isHidden") }
		if hidden(s.Results.WaitingView()) || !hidden(s.Results.StatusView()) || hidden(s.JSON.NoteView()) {
			t.Errorf("running: waiting hidden %v, status line hidden %v, JSON note hidden %v",
				hidden(s.Results.WaitingView()), hidden(s.Results.StatusView()), hidden(s.JSON.NoteView()))
		}
	})

	close(hold)
	waitDone(t, r)
	waitMain(t, "done", func() bool { snap, _ := s.Results.Snapshot(); return snap.State == app.RunDone })

	onMain(t, func() {
		hidden := func(v objc.ID) bool { return objc.Send[bool](v, "isHidden") }
		if got := s.JSON.StatusText(); got != "" || !hidden(s.JSON.NoteView()) {
			t.Errorf("done: JSON status %q, note hidden %v", got, hidden(s.JSON.NoteView()))
		}

		if !hidden(s.Results.WaitingView()) || hidden(s.Results.StatusView()) || s.Results.StatusText() == "" {
			t.Errorf("done: waiting hidden %v, status %q", hidden(s.Results.WaitingView()), s.Results.StatusText())
		}

		s.Results.Reset()

		if got := objc.GoString(objc.Msg(s.JSON.NoteView(), "stringValue")); got != jsonBeforeRun {
			t.Errorf("after Reset the JSON note is %q", got)
		}
	})
}

// A finished job's status says "slot" once: its slot time in slot-seconds,
// then the cost as its own part, not "slot 1.2 s (<$0.01 slot)".
func TestStatusSlotWording(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var r *app.Run

	onMain(t, func() {
		s.Results.SetPricing(app.DefaultPricing())
		s.RunSQL("SELECT order_id FROM orders LIMIT 100")
		r = s.Results.Current()
	})

	waitDone(t, r)
	waitMain(t, "done", func() bool { snap, _ := s.Results.Snapshot(); return snap.State == app.RunDone })

	onMain(t, func() {
		status := s.Results.StatusText()
		want := app.SlotSecondUnit + " · <$0.01 · "

		if strings.Count(status, "slot") != 1 || !strings.Contains(status, want) || strings.Contains(status, "(<") {
			t.Errorf("status %q: want one \"slot\" and %q, no parenthesised cost", status, want)
		}
	})
}
