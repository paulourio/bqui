//go:build darwin

package ui

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
)

// quitBackend runs every query until it is stopped, naming its job at
// once, and holds each jobs.cancel until release closes. It counts the
// queries sent (a cancelled one sends nothing, as bq.Client does).
type quitBackend struct {
	*app.FakeBackend
	inQuery, cancelling chan struct{}
	release             chan struct{}
	queries, cancels    atomic.Int32
}

func (b *quitBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	if req.DryRun {
		return b.FakeBackend.Query(ctx, req)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	b.queries.Add(1)
	req.OnJob(bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_quit"})
	b.inQuery <- struct{}{}
	<-ctx.Done()

	return nil, ctx.Err()
}

func (b *quitBackend) CancelJob(context.Context, bq.JobRef) error {
	b.cancelling <- struct{}{}
	<-b.release
	b.cancels.Add(1)

	return nil
}

func newQuitBackend() *quitBackend {
	return &quitBackend{
		FakeBackend: &app.FakeBackend{}, inQuery: make(chan struct{}, 8),
		cancelling: make(chan struct{}, 8), release: make(chan struct{}),
	}
}

// quitShell is a library shell on be with a stop tracker of its own, so
// other tests' stops and a quit's refusal of new runs stay apart.
func quitShell(t *testing.T, be *quitBackend) *Shell {
	t.Helper()

	s, _, _ := newLibraryShellWith(t, func(o *Options) {
		o.Queries, o.Stops = be, &app.StopTracker{}
	}, "SELECT 1")

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	return s
}

func waitQuery(t *testing.T, be *quitBackend) {
	t.Helper()

	select {
	case <-be.inQuery:
	case <-time.After(10 * time.Second):
		t.Fatal("the query never started")
	}
}

// busyQuitShell is a quitShell whose query runs until stopped.
func busyQuitShell(t *testing.T) (*Shell, *quitBackend) {
	t.Helper()

	be := newQuitBackend()
	s := quitShell(t, be)

	onMain(t, func() { s.RunSQL("SELECT 1") })
	waitQuery(t, be)

	return s, be
}

func prepareQuit(t *testing.T, s *Shell) chan bool {
	t.Helper()

	replies := make(chan bool, 2)

	onMain(t, func() { s.App.PrepareQuit(func(ok bool) { replies <- ok }) })

	return replies
}

func wantReply(t *testing.T, replies chan bool, want bool, what string) {
	t.Helper()

	select {
	case ok := <-replies:
		if ok != want {
			t.Fatalf("%s: quit = %v, want %v", what, ok, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: the quit never answered", what)
	}
}

func wantNoReply(t *testing.T, replies chan bool, what string) {
	t.Helper()

	select {
	case ok := <-replies:
		t.Fatalf("%s: quit = %v before BigQuery had the cancel", what, ok)
	case <-time.After(300 * time.Millisecond):
	}
}

func wantCancelling(t *testing.T, be *quitBackend) {
	t.Helper()

	select {
	case <-be.cancelling:
	case <-time.After(10 * time.Second):
		t.Fatal("jobs.cancel never sent")
	}
}

// questions reads, on the main thread, how many questions were asked.
func questions(t *testing.T, asked *int) int {
	t.Helper()

	var n int

	onMain(t, func() { n = *asked })

	return n
}

// ⌘Q with a query running asks once, app-wide: Cancel keeps the app and
// the query; Stop and Quit stops it and answers only once BigQuery has
// the job's cancel, with the window saying so meanwhile.
func TestQuitAsksAndWaitsForCancel(t *testing.T) {
	s, be := busyQuitShell(t)
	defer onMain(t, s.Close)

	asked := 0

	onMain(t, func() { answerWith(s, &asked, appkit.AlertSecond) })
	wantReply(t, prepareQuit(t, s), false, "Cancel")

	onMain(t, func() {
		if asked != 1 || !s.busy() {
			t.Errorf("after Cancel: asked %d times, busy %v; want once, still running", asked, s.busy())
		}

		answerWith(s, &asked, appkit.AlertFirst)
	})

	replies := prepareQuit(t, s)
	wantCancelling(t, be)
	wantNoReply(t, replies, "Stop and Quit")

	waitMain(t, "the status naming the wait", func() bool {
		return s.quitStops.waiting && s.App.stops().Pending() > 0
	})

	close(be.release)
	wantReply(t, replies, true, "Stop and Quit")

	if n, q := be.cancels.Load(), questions(t, &asked); n != 1 || q != 2 {
		t.Fatalf("cancels %d, questions %d; want 1 and 2", n, q)
	}
}

// A second quit request while the quit waits for the cancels quits at
// once, answering the waiting quit too.
func TestSecondQuitDuringStopWaitQuitsAtOnce(t *testing.T) {
	s, be := busyQuitShell(t)
	defer onMain(t, s.Close)
	defer close(be.release)

	asked := 0

	onMain(t, func() { answerWith(s, &asked, appkit.AlertFirst) })

	first := prepareQuit(t, s)
	wantCancelling(t, be)

	second := prepareQuit(t, s)
	wantReply(t, second, true, "second quit")
	wantReply(t, first, true, "waiting quit")

	if q := questions(t, &asked); q != 1 {
		t.Fatalf("asked %d times, want once", q)
	}
}

// A query started while the quit waits for the cancels does not outlive
// the quit: it is refused before it reaches BigQuery, and the quit still
// answers only once the first query's cancel is in.
func TestRunDuringStopWaitIsRefused(t *testing.T) {
	s, be := busyQuitShell(t)
	defer onMain(t, s.Close)

	asked := 0

	onMain(t, func() { answerWith(s, &asked, appkit.AlertFirst) })

	replies := prepareQuit(t, s)
	wantCancelling(t, be)

	onMain(t, func() { s.RunSQL("SELECT 2") })

	select {
	case <-be.inQuery:
		t.Error("a query started during the quit's wait reached BigQuery")
	case <-time.After(300 * time.Millisecond):
	}

	wantNoReply(t, replies, "run during the wait")
	close(be.release)
	wantReply(t, replies, true, "quit")

	if n := be.queries.Load(); n != 1 {
		t.Fatalf("queries sent %d, want 1", n)
	}

	if n := be.cancels.Load(); n != 1 {
		t.Fatalf("cancels %d, want 1", n)
	}
}

// A quit request that comes again while the quit asks its questions gets
// the same answer and asks nothing more.
func TestReenteredQuitAsksOnce(t *testing.T) {
	s, be := busyQuitShell(t)
	defer onMain(t, s.Close)
	defer close(be.release)

	asked := 0
	again := make(chan bool, 2)

	onMain(t, func() {
		s.confirm = func(string, string, ...string) int {
			asked++
			if asked == 1 {
				s.App.PrepareQuit(func(ok bool) { again <- ok })
			}

			return appkit.AlertSecond
		}
	})

	wantReply(t, prepareQuit(t, s), false, "first request")
	wantReply(t, again, false, "request during the question")

	// A request handled as a quit of its own would ask on a later turn
	// (after the editor's reports): give it time to.
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if q := questions(t, &asked); q != 1 {
			t.Fatalf("asked %d times, want once", q)
		}
	}
}

// Closing the last window while a query runs asks the quit question
// first: Cancel keeps the window; Stop and Quit lets it close, and the
// quit that follows asks nothing more and waits for the cancel.
func TestLastWindowCloseAsksWhenBusy(t *testing.T) {
	s, be := busyQuitShell(t)
	defer onMain(t, s.Close)

	asked := 0

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertSecond)

		if s.shouldClose() || asked != 1 {
			t.Fatalf("Cancel: the last busy window closed (asked %d)", asked)
		}

		answerWith(s, &asked, appkit.AlertFirst)

		if !s.shouldClose() || asked != 2 {
			t.Fatalf("Stop and Quit: the last window stayed (asked %d)", asked)
		}
	})

	replies := prepareQuit(t, s)
	wantCancelling(t, be)
	close(be.release)
	wantReply(t, replies, true, "quit after the close")

	if q := questions(t, &asked); q != 2 || be.cancels.Load() != 1 {
		t.Fatalf("asked %d, cancels %d; want 2 and 1", q, be.cancels.Load())
	}
}

// A quit vetoed after the last window's Stop and Quit (unsaved Settings
// edits kept) forgets that answer: the next quit asks again.
func TestVetoedQuitAsksAgain(t *testing.T) {
	s, be := busyQuitShell(t)
	defer onMain(t, s.Close)
	defer close(be.release)

	asked := 0

	onMain(t, func() {
		answerWith(s, &asked, appkit.AlertFirst)

		if !s.shouldClose() || asked != 1 {
			t.Fatalf("Stop and Quit: the last window stayed (asked %d)", asked)
		}

		s.App.quitVeto = func() bool { return true }
		if s.App.CanTerminate() {
			t.Fatal("the veto let the quit go on")
		}

		answerWith(s, &asked, appkit.AlertSecond)
	})

	wantReply(t, prepareQuit(t, s), false, "quit after the veto")

	if q := questions(t, &asked); q != 2 {
		t.Fatalf("asked %d times, want the quit after the veto to ask again", q)
	}
}

// A preview going in an inspector window counts as running work: the quit
// asks, and Stop and Quit stops it and waits for its cancel.
func TestQuitAsksForInspectorWindowRun(t *testing.T) {
	be := newQuitBackend()
	s := quitShell(t, be)
	defer onMain(t, s.Close)
	defer onMain(t, s.closeInspectorWindows)

	orders := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "sales", Name: "orders"}

	var w *InspectorWindow

	onMain(t, func() {
		w = s.OpenObjectInspectorWindow(orders)
		w.runner.Start(bq.QueryRequest{Project: app.FakeProject, SQL: "SELECT 1"})
	})
	waitQuery(t, be)

	asked := 0

	onMain(t, func() {
		if s.busy() {
			t.Fatal("the editor window itself is busy; the test needs it idle")
		}

		answerWith(s, &asked, appkit.AlertSecond)
	})
	wantReply(t, prepareQuit(t, s), false, "Cancel")

	onMain(t, func() { answerWith(s, &asked, appkit.AlertFirst) })

	replies := prepareQuit(t, s)
	wantCancelling(t, be)
	close(be.release)
	wantReply(t, replies, true, "Stop and Quit")

	if q := questions(t, &asked); q != 2 || be.cancels.Load() < 1 {
		t.Fatalf("asked %d, cancels %d; want 2 and at least 1", q, be.cancels.Load())
	}
}

// The control: an idle window's quit asks nothing and answers at once.
func TestQuitIdleAsksNothing(t *testing.T) {
	s := quitShell(t, newQuitBackend())
	defer onMain(t, s.Close)

	asked := 0

	onMain(t, func() { answerWith(s, &asked, appkit.AlertSecond) })
	wantReply(t, prepareQuit(t, s), true, "idle quit")

	if q := questions(t, &asked); q != 0 {
		t.Fatalf("asked %d times, want none", q)
	}
}
