//go:build darwin

package ui

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// flakyProjects fails ListProjects fails times (always when fails < 0)
// with err, then lists the fake's projects. With hold set, each call
// first waits for hold to close (or its context to end).
type flakyProjects struct {
	*app.FakeBackend

	fails int32
	err   error
	hold  chan struct{}
	calls atomic.Int32
}

func (f *flakyProjects) ListProjects(ctx context.Context) ([]bq.Project, error) {
	n := f.calls.Add(1)

	if f.hold != nil {
		select {
		case <-f.hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	if f.fails < 0 || n <= f.fails {
		return nil, f.err
	}

	return f.FakeBackend.ListProjects(ctx)
}

var errProjectsUnavailable = &googleapi.Error{Code: http.StatusServiceUnavailable, Message: "backend unavailable"}

// newProjectsShell builds a Shell whose project list comes from f, with
// three tries waiting first, then twice as long, and live health.
func newProjectsShell(t *testing.T, f *flakyProjects, first time.Duration) *Shell {
	t.Helper()

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       f,
			Queries:       f.FakeBackend,
			Jobs:          f.FakeBackend,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: "bqui-test"},
			ProjectRetry:  app.RetryPolicy{Tries: 3, First: first, Factor: 2, Max: 4 * first, Timeout: 10 * time.Second},
		})
		if err != nil {
			t.Fatal(err)
		}

		// Health as in live mode, without probing anything real.
		s.opts.Live = true
	})

	t.Cleanup(func() { onMain(t, s.StopProjectList) })

	return s
}

// waitFor polls cond on the main thread until it holds, for at most 5 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for {
		var ok bool

		onMain(t, func() { ok = cond() })

		if ok {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// billingTitles are the billing pull-down's item titles. Main thread.
func billingTitles(s *Shell) []string {
	var out []string
	for _, t := range objc.ArrayItems(objc.Msg(s.Bar.billing, "itemTitles")) {
		out = append(out, objc.GoString(t))
	}

	return out
}

// billingNote is the pull-down's item that contains sub, or "".
func billingNote(s *Shell, sub string) string {
	for _, t := range billingTitles(s) {
		if strings.Contains(t, sub) {
			return t
		}
	}

	return ""
}

func bigQueryHealth(s *Shell) app.ServiceHealth {
	for _, svc := range s.HealthSnapshot().Services {
		if svc.Name == "BigQuery" {
			return svc
		}
	}

	return app.ServiceHealth{}
}

func loadDone(s *Shell) bool {
	st := s.projects.state

	return !st.Running && !st.Waiting
}

// TestProjectListRetriesUnderCap is the control for the cap: a list that
// fails one try fewer than the cap fills the pull-down, with no problem
// shown.
func TestProjectListRetriesUnderCap(t *testing.T) {
	f := &flakyProjects{FakeBackend: &app.FakeBackend{}, fails: 2, err: errProjectsUnavailable}
	s := newProjectsShell(t, f, 20*time.Millisecond)

	waitFor(t, "the project list", func() bool { return loadDone(s) })

	if n := f.calls.Load(); n != 3 {
		t.Errorf("%d calls, want 3", n)
	}

	onMain(t, func() {
		if titles := billingTitles(s); !slices.Contains(titles, app.FakeProject) {
			t.Errorf("pull-down %q does not list %s", titles, app.FakeProject)
		}

		if h := bigQueryHealth(s); h.State != app.HealthOK {
			t.Errorf("health %v %q, want OK", h.State, h.Detail)
		}

		if s.Results.problem {
			t.Error("the results pane shows a problem after a load that succeeded")
		}
	})
}

// TestProjectListGivesUp: a list that always fails stops at the cap and
// says so in the pull-down, the health and the results pane.
func TestProjectListGivesUp(t *testing.T) {
	f := &flakyProjects{FakeBackend: &app.FakeBackend{}, fails: -1, err: errProjectsUnavailable}
	s := newProjectsShell(t, f, 20*time.Millisecond)

	waitFor(t, "the retries to give up", func() bool { return loadDone(s) })

	time.Sleep(100 * time.Millisecond) // no fourth try comes

	if n := f.calls.Load(); n != 3 {
		t.Errorf("%d calls, want 3", n)
	}

	onMain(t, func() {
		if note := billingNote(s, "gave up after 3 tries"); note == "" {
			t.Errorf("pull-down %q does not name the cap", billingTitles(s))
		}

		if h := bigQueryHealth(s); h.State != app.HealthError || !strings.Contains(h.Detail, "gave up after 3 tries") {
			t.Errorf("health %v %q, want an error naming the cap", h.State, h.Detail)
		}

		if !s.Results.problem {
			t.Error("the results pane shows no problem")
		}
	})
}

// TestProjectListNotRetryable: a permission error is final at once.
func TestProjectListNotRetryable(t *testing.T) {
	denied := &googleapi.Error{Code: http.StatusForbidden, Message: "Access Denied: denied"}
	f := &flakyProjects{FakeBackend: &app.FakeBackend{}, fails: -1, err: denied}
	s := newProjectsShell(t, f, 20*time.Millisecond)

	waitFor(t, "the project list", func() bool { return loadDone(s) })

	if n := f.calls.Load(); n != 1 {
		t.Errorf("%d calls, want 1", n)
	}

	onMain(t, func() {
		if !slices.Contains(billingTitles(s), "⚠︎ Permission denied") {
			t.Errorf("pull-down %q, want the plain permission note", billingTitles(s))
		}
	})
}

// longWait is a first wait no test lets elapse: a test that acts between
// tries must not race the next try, however busy the main thread is.
const longWait = 30 * time.Second

// TestProjectListWaitingState: between tries the pull-down and the health
// say a try is coming, and the results pane stays quiet.
func TestProjectListWaitingState(t *testing.T) {
	f := &flakyProjects{FakeBackend: &app.FakeBackend{}, fails: -1, err: errProjectsUnavailable}
	s := newProjectsShell(t, f, longWait)

	waitFor(t, "the first wait", func() bool { return s.projects.state.Waiting })

	onMain(t, func() {
		if note := billingNote(s, "trying again (2 of 3)"); note == "" {
			t.Errorf("pull-down %q does not say a try is coming", billingTitles(s))
		}

		if h := bigQueryHealth(s); h.State != app.HealthDegraded || !strings.HasPrefix(h.Detail, "Retrying:") {
			t.Errorf("health %v %q, want degraded Retrying", h.State, h.Detail)
		}

		if s.Results.problem {
			t.Error("the results pane shows a problem before the retries end")
		}
	})
}

// TestProjectListHandPickStops: picking a billing project by hand ends
// the retries, without a problem in the results pane. The control is
// TestProjectListGivesUp, which reaches the cap without the pick.
func TestProjectListHandPickStops(t *testing.T) {
	f := &flakyProjects{FakeBackend: &app.FakeBackend{}, fails: -1, err: errProjectsUnavailable}
	s := newProjectsShell(t, f, longWait)

	waitFor(t, "the first wait", func() bool { return s.projects.state.Waiting })
	onMain(t, func() { s.PickBillingProject("picked-by-hand") })
	waitFor(t, "the retries to stop", func() bool { return loadDone(s) })

	if n := f.calls.Load(); n != 1 {
		t.Errorf("%d calls after the pick, want 1", n)
	}

	onMain(t, func() {
		if s.Results.problem {
			t.Error("the results pane shows a problem after a hand pick")
		}

		if note := billingNote(s, "trying again"); note != "" {
			t.Errorf("pull-down still says %q", note)
		}

		if s.settings.BillingProject != "picked-by-hand" {
			t.Errorf("billing project %q", s.settings.BillingProject)
		}
	})
}

// TestProjectListHandPickDuringTry: a hand pick while a try runs lets
// that try finish. A failing try is then not retried, and nothing is
// shown in the results pane; a try that succeeds fills the pull-down.
func TestProjectListHandPickDuringTry(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fails int32
	}{{"try fails", -1}, {"try succeeds", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			hold := make(chan struct{})
			f := &flakyProjects{FakeBackend: &app.FakeBackend{}, fails: tc.fails, err: errProjectsUnavailable, hold: hold}
			s := newProjectsShell(t, f, 20*time.Millisecond)

			waitFor(t, "the first try", func() bool { return s.projects.state.Running && f.calls.Load() == 1 })
			onMain(t, func() { s.PickBillingProject("picked-by-hand") })
			close(hold)
			waitFor(t, "the try to finish", func() bool { return loadDone(s) })

			if n := f.calls.Load(); n != 1 {
				t.Errorf("%d calls, want the running try only", n)
			}

			onMain(t, func() {
				if s.Results.problem {
					t.Error("the results pane shows a problem after a hand pick")
				}

				listed := slices.Contains(billingTitles(s), app.FakeProject)
				if want := tc.fails == 0; listed != want {
					t.Errorf("pull-down %q lists %s: %v, want %v", billingTitles(s), app.FakeProject, listed, want)
				}
			})
		})
	}
}

// TestProjectListRefreshRestarts: a refresh while waiting replaces the
// load and starts again at its first try; one load runs at a time.
func TestProjectListRefreshRestarts(t *testing.T) {
	f := &flakyProjects{FakeBackend: &app.FakeBackend{}, fails: -1, err: errProjectsUnavailable}
	s := newProjectsShell(t, f, longWait)

	for want := int32(1); want <= 3; want++ {
		waitFor(t, "a wait", func() bool { return s.projects.state.Waiting && f.calls.Load() == want })

		if want < 3 {
			onMain(t, s.LoadProjects)
		}
	}

	if n := f.calls.Load(); n != 3 {
		t.Errorf("%d calls, want 3 (one per load)", n)
	}

	onMain(t, func() {
		if st := s.projects.state; !st.Waiting || st.Try != 1 {
			t.Errorf("state %+v, want the newest load waiting after its first try", st)
		}
	})
}

// TestProjectListStopOnQuit: StopProjectList ends the load at once, in
// its wait.
func TestProjectListStopOnQuit(t *testing.T) {
	f := &flakyProjects{FakeBackend: &app.FakeBackend{}, fails: -1, err: errProjectsUnavailable}
	s := newProjectsShell(t, f, longWait)

	waitFor(t, "the first wait", func() bool { return s.projects.state.Waiting })
	onMain(t, s.StopProjectList)
	waitFor(t, "the load to end", func() bool { return loadDone(s) })

	if n := f.calls.Load(); n != 1 {
		t.Errorf("%d calls after the stop, want 1", n)
	}
}
