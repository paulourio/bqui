//go:build darwin

package ui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

const testCopyErr = "PARTITIONS copy p.d.copy: googleapi: Error 403: Access Denied"

// withIndexStatus makes s's App report st as the index status; set
// changes it later.
func withIndexStatus(s *Shell, st catalog.CatalogIndexStatus) (set func(catalog.CatalogIndexStatus)) {
	var mu sync.Mutex

	s.indexStatus = func() catalog.CatalogIndexStatus {
		mu.Lock()
		defer mu.Unlock()

		return st
	}

	return func(next catalog.CatalogIndexStatus) {
		mu.Lock()
		st = next
		mu.Unlock()
	}
}

func copyErrStatus(at time.Time) catalog.CatalogIndexStatus {
	st := catalog.CatalogIndexStatus{Enabled: true}
	st.ObjectTimes.CopyError, st.ObjectTimes.CopyErrorAt = testCopyErr, at

	return st
}

func TestCatalogCopyErrorInSettings(t *testing.T) {
	s := newReleaseShell(t)
	at := time.Date(2026, 12, 10, 14, 3, 0, 0, time.Local)
	set := withIndexStatus(s, copyErrStatus(at))

	onMain(t, func() {
		s.ShowPreferences()

		p := s.prefs
		defer objc.Msg(p.window, "orderOut:", objc.Nil)

		row := p.rowFor(p.pane, copyProblemPath)
		if row == nil || row.problem == objc.Nil {
			t.Fatal("the PARTITIONS copy row has no problem label")
		}

		text := objc.GoString(objc.Msg(row.problem, "stringValue"))
		if objc.Send[bool](row.problem, "isHidden") || !strings.Contains(text, "Error 403: Access Denied") ||
			!strings.Contains(text, "2026-12-10 14:03") {
			t.Errorf("problem label %q (hidden %v)", text, objc.Send[bool](row.problem, "isHidden"))
		}

		if id := objc.GoString(objc.Msg(row.problem, "identifier")); id != "settings-problem-"+copyProblemPath {
			t.Errorf("identifier = %q", id)
		}

		// The row's height follows the label.
		shown := objc.Send[appkit.Size](row.view, "fittingSize").Height

		set(catalog.CatalogIndexStatus{Enabled: true})
		s.onCatalogStatus()

		if !objc.Send[bool](row.problem, "isHidden") {
			t.Error("the problem label stays after the failure cleared")
		}

		if hidden := objc.Send[appkit.Size](row.view, "fittingSize").Height; hidden >= shown {
			t.Errorf("the row is %v high with the problem and %v without", shown, hidden)
		}

		// Control: no other row has a problem label.
		if other := p.rowFor(p.pane, "ui.catalog.information_schema_columns_table"); other == nil || other.problem != objc.Nil {
			t.Errorf("the columns table row: %+v", other)
		}
	})
}

func TestCatalogCopyErrorInStatusBar(t *testing.T) {
	s := newReleaseShell(t)
	withIndexStatus(s, copyErrStatus(time.Now()))

	onMain(t, func() {
		s.onCatalogStatus()

		if m := s.Bar.Message(); m.Level != app.StatusWarning || !strings.Contains(m.Text, "PARTITIONS copy p.d.copy") {
			t.Errorf("status bar = %+v", m)
		}

		before := s.Bar.Posted()
		s.onCatalogStatus()

		if n := s.Bar.Posted(); n != before {
			t.Errorf("the same failure posted again: %d messages, then %d", before, n)
		}

		// The health snapshot reads the merged status. The test shell is
		// not live, so it is made live for the snapshot alone.
		s.opts.Live = true
		snap := s.HealthSnapshot()
		s.opts.Live = false

		for _, svc := range snap.Services {
			if svc.Name == "Catalog" && (svc.State != app.HealthDegraded || svc.Problem.Message != testCopyErr) {
				t.Errorf("Catalog health = %v %q %+v", svc.State, svc.Detail, svc.Problem)
			}
		}

		if label := snap.ShortLabel(); label != "Catalog" && !strings.HasSuffix(label, " issues") {
			t.Errorf("health short label = %q", label)
		}
	})
}

func TestCatalogTimesProgressInStatusBar(t *testing.T) {
	s := newReleaseShell(t)
	st := catalog.CatalogIndexStatus{Enabled: true}
	st.ObjectTimes = catalog.ObjectTimesStatus{Running: true, PairsDone: 1, PairsTotal: 3}
	set := withIndexStatus(s, st)

	onMain(t, func() {
		s.onCatalogStatus()

		if m := s.Bar.Message(); m.Text != "Reading catalog times: 1 of 3 locations…" {
			t.Errorf("status bar = %+v", m)
		}

		set(catalog.CatalogIndexStatus{Enabled: true})
		s.onCatalogStatus()

		if m := s.Bar.Message(); strings.Contains(m.Text, "Reading catalog times") {
			t.Errorf("the progress line stayed: %+v", m)
		}
	})
}

// timesFake is the store Telescope's refresh asks: it records each call's
// context and request, waits for release when set, and reports a refresh
// that queried something.
type timesFake struct {
	mu       sync.Mutex
	ctxs     []context.Context
	reqs     []catalog.ObjectTimesRequest
	release  chan struct{}
	returned int
}

func (f *timesFake) RefreshObjectTimes(ctx context.Context, req catalog.ObjectTimesRequest) (catalog.ObjectTimesRefresh, error) {
	f.mu.Lock()
	f.ctxs = append(f.ctxs, ctx)
	f.reqs = append(f.reqs, req)
	release := f.release
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.returned++
		f.mu.Unlock()
	}()

	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return catalog.ObjectTimesRefresh{}, ctx.Err()
		}
	}

	return catalog.ObjectTimesRefresh{Pairs: 1, Queried: 1, Queries: 1, Rows: 2}, nil
}

func (f *timesFake) returns() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.returned
}

func (f *timesFake) CatalogIndexStatus() catalog.CatalogIndexStatus {
	return catalog.CatalogIndexStatus{Enabled: true}
}

func (f *timesFake) calls() []context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]context.Context(nil), f.ctxs...)
}

// liveTelescope makes s live with f as the refresh's store for the test.
func liveTelescope(t *testing.T, s *Shell, f *timesFake) {
	t.Helper()
	onMain(t, func() {
		s.opts.Live = true
		s.timesStore = f
	})
	t.Cleanup(func() {
		onMain(t, func() {
			s.closePicker()
			s.opts.Live = false
		})
	})
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()

	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}

	t.Fatalf("timed out waiting for %s", what)
}

func TestTelescopeOpenRefreshesTimes(t *testing.T) {
	s := newReleaseShell(t)
	f := &timesFake{}
	liveTelescope(t, s, f)

	onMain(t, func() { s.openPicker() })
	waitUntil(t, "the refresh", func() bool { return len(f.calls()) == 1 })

	onMain(t, func() {
		if in := s.timesInput(); in.Billing != s.BillingProject() || in.CopyID != s.partitionSnapshot().ID {
			t.Errorf("refresh input = %+v", in)
		}

		if f.reqs[0].PartitionsCopy != nil {
			t.Errorf("a refresh without a copy setting sent %+v", f.reqs[0].PartitionsCopy)
		}

		w := s.searchWin
		for _, p := range []string{"past:1d", "between:30d-15d orders", "past:7d x"} {
			w.request.Prompt = p
			w.search()
		}

		s.openPicker() // a re-focus, not an open
	})
	pumpMain(t) // a refresh starts as the session does, before New returns

	if n := len(f.calls()); n != 1 {
		t.Fatalf("typing and a re-focus ran the refresh: %d calls", n)
	}

	onMain(t, func() { s.closePicker() })

	select {
	case <-f.calls()[0].Done():
	case <-time.After(2 * time.Second):
		t.Fatal("closing Telescope did not cancel the refresh")
	}

	onMain(t, func() { s.openPicker() })
	waitUntil(t, "the second open's refresh", func() bool { return len(f.calls()) == 2 })

	// Control: demo mode runs no refresh.
	onMain(t, func() {
		s.closePicker()
		s.opts.Live = false

		if s.telescopeTimesRefresh(nil, nil) != nil {
			t.Error("demo mode has a refresh")
		}

		s.opts.Live = true
	})
}

// TestTelescopeRefreshSearchesAgain checks the outcome: the status line,
// and a new search only when the refresh read something while the same
// Telescope is open with a window in its prompt.
func TestTelescopeRefreshSearchesAgain(t *testing.T) {
	s := newReleaseShell(t)
	liveTelescope(t, s, &timesFake{})

	for _, tc := range []struct {
		prompt string
		close  bool
		want   bool
	}{
		// The closed case runs first: it must post no status line.
		{"past:1d", true, false},
		{"past:1d", false, true},
		{"orders", false, false}, // no window
	} {
		f := &timesFake{release: make(chan struct{})}
		onMain(t, func() { s.timesStore = f })

		var gen, posted uint64

		onMain(t, func() { s.openPicker() })
		waitUntil(t, "the refresh", func() bool { return len(f.calls()) == 1 })
		onMain(t, func() {
			w := s.searchWin
			w.request.Prompt = tc.prompt
			w.search()
			gen, posted = w.generation, s.Bar.Posted()

			if tc.close {
				s.closePicker()
			}
		})

		close(f.release)
		waitUntil(t, "the refresh to return", func() bool { return f.returns() == 1 })

		if !tc.close {
			// The outcome reaches the main thread with its status line.
			waitUntil(t, "the outcome", func() bool {
				var n uint64

				onMain(t, func() { n = s.Bar.Posted() })

				return n > posted
			})
		}

		pumpMain(t)

		onMain(t, func() {
			again := s.searchWin != nil && s.searchWin.generation > gen
			if again != tc.want {
				t.Errorf("%q (closed %v): searched again %v, want %v", tc.prompt, tc.close, again, tc.want)
			}

			if read := strings.Contains(s.Bar.Message().Text, "Catalog times read: 2 updates"); read == tc.close {
				t.Errorf("%q (closed %v): status line %q", tc.prompt, tc.close, s.Bar.Message().Text)
			}

			s.closePicker()
		})
	}
}

// TestUnifiedSidebarResolvesOncePerFilter checks that the sidebar resolves
// its windows at the Explorer's instant, set when the filter is, and not
// again at each rebuild.
func TestUnifiedSidebarResolvesOncePerFilter(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		s.unified.SetFilter("past:1d")

		at := s.Explorer.Model.FilterAt()
		if at.IsZero() || !s.unified.builtAt.Equal(at) {
			t.Fatalf("the sidebar built at %v, the Explorer filters at %v", s.unified.builtAt, at)
		}

		time.Sleep(2 * time.Millisecond) // the clock moves on
		s.unified.Refresh()

		if !s.unified.builtAt.Equal(at) {
			t.Errorf("a rebuild resolved the window again: %v, want %v", s.unified.builtAt, at)
		}

		s.unified.SetFilter("")
	})
}
