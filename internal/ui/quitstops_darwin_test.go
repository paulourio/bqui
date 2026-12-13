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
// once, and holds each jobs.cancel until release closes.
type quitBackend struct {
	*app.FakeBackend
	inQuery, cancelling chan struct{}
	release             chan struct{}
	cancels             atomic.Int32
}

func (b *quitBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	if req.DryRun {
		return b.FakeBackend.Query(ctx, req)
	}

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

// busyQuitShell is a library shell whose query runs until stopped.
func busyQuitShell(t *testing.T) (*Shell, *quitBackend) {
	t.Helper()

	be := &quitBackend{
		FakeBackend: &app.FakeBackend{}, inQuery: make(chan struct{}, 4),
		cancelling: make(chan struct{}, 4), release: make(chan struct{}),
	}

	s, _, _ := newLibraryShellWith(t, func(o *Options) { o.Queries = be }, "SELECT 1")

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() { s.RunSQL("SELECT 1") })

	select {
	case <-be.inQuery:
	case <-time.After(10 * time.Second):
		t.Fatal("the query never started")
	}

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

func wantCancelling(t *testing.T, be *quitBackend) {
	t.Helper()

	select {
	case <-be.cancelling:
	case <-time.After(10 * time.Second):
		t.Fatal("jobs.cancel never sent")
	}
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

	select {
	case ok := <-replies:
		t.Fatalf("quit = %v before BigQuery had the cancel", ok)
	case <-time.After(300 * time.Millisecond):
	}

	waitMain(t, "the status naming the wait", func() bool {
		return s.App.quitStops.reply != nil && app.ProcessStops().Pending() > 0
	})

	close(be.release)
	wantReply(t, replies, true, "Stop and Quit")

	if n := be.cancels.Load(); n != 1 || asked != 2 {
		t.Fatalf("cancels %d, questions %d; want 1 and 2", n, asked)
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

	if asked != 1 {
		t.Fatalf("asked %d times, want once", asked)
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

	if asked != 2 || be.cancels.Load() != 1 {
		t.Fatalf("asked %d, cancels %d; want 2 and 1", asked, be.cancels.Load())
	}
}

// The control: an idle window's quit asks nothing and answers at once.
func TestQuitIdleAsksNothing(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	asked := 0

	onMain(t, func() { answerWith(s, &asked, appkit.AlertSecond) })
	wantReply(t, prepareQuit(t, s), true, "idle quit")

	if asked != 0 {
		t.Fatalf("asked %d times, want none", asked)
	}
}
