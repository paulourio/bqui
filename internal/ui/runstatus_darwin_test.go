//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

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
