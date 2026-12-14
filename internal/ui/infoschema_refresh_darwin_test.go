//go:build darwin

package ui

import (
	"context"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"sync/atomic"
)

// twoLiveWindows opens a second window beside a library shell, both live,
// with the first one's INFORMATION_SCHEMA refresh held until gate closes
// and counted in calls. The caller closes gate.
func twoLiveWindows(t *testing.T, calls *atomic.Int64, gate chan struct{}) (w1, w2 *Shell) {
	t.Helper()

	w1, _, _ = newLibraryShell(t, "SELECT 1")

	onMain(t, func() {
		w2 = w1.NewWindow()
		if w2 == nil {
			t.Error("NewWindow returned nil") // no t.Fatal inside onMain

			return
		}

		w1.opts.Live, w2.opts.Live = true, true

		hold := func(context.Context, []string) (catalog.InfoSchemaRefresh, error) {
			calls.Add(1)
			<-gate

			return catalog.InfoSchemaRefresh{}, nil
		}
		w1.refreshInfoSchema, w2.refreshInfoSchema = hold, hold
	})

	return w1, w2
}

// A second request for the same refresh while one runs joins it, from the
// same window or another: one INFORMATION_SCHEMA read, and every window
// that asked hears the outcome once. Each request used to start its own.
func TestInfoSchemaRefreshJoinsTheOneInFlight(t *testing.T) {
	var calls atomic.Int64

	gate := make(chan struct{})
	w1, w2 := twoLiveWindows(t, &calls, gate)

	defer onMain(t, func() {
		w1.Close()

		if w2 != nil {
			w2.Close()
		}
	})

	if w2 == nil {
		close(gate)

		return
	}

	onMain(t, func() {
		w1.RefreshInformationSchema()
		w2.RefreshInformationSchema()
		w1.RefreshInformationSchema()
	})

	if !waitFor(5*time.Second, func() bool { return calls.Load() > 0 }) {
		close(gate)
		t.Fatal("the refresh did not start")
	}

	time.Sleep(100 * time.Millisecond) // a second refresh would have started by now
	close(gate)

	waitMain(t, "both windows told", func() bool { return w1.refresh.done > 0 && w2.refresh.done > 0 })

	if n := calls.Load(); n != 1 {
		t.Errorf("%d INFORMATION_SCHEMA refreshes for three requests in flight together, want 1", n)
	}

	onMain(t, func() {
		if w1.refresh.done != 1 || w2.refresh.done != 1 || w2.refresh.last == "" {
			t.Errorf("outcomes: window 1 %d, window 2 %d (%q); want one each", w1.refresh.done, w2.refresh.done, w2.refresh.last)
		}
	})

	// Control: once it ended, a new request starts a new refresh.
	onMain(t, w2.RefreshInformationSchema)

	if !waitFor(5*time.Second, func() bool { return calls.Load() == 2 }) {
		t.Errorf("a request after the refresh ended started %d refreshes in all, want 2", calls.Load())
	}
}

// The windows refetch after a refresh even when the window that asked has
// closed meanwhile: the outcome goes through the app, not that window.
func TestInfoSchemaRefreshOutlivesTheWindowThatAsked(t *testing.T) {
	var calls atomic.Int64

	gate := make(chan struct{})
	w1, w2 := twoLiveWindows(t, &calls, gate)

	defer onMain(t, func() {
		if w2 != nil {
			w2.Close()
		}
	})

	if w2 == nil {
		close(gate)
		onMain(t, w1.Close)

		return
	}

	onMain(t, func() {
		w2.Inspector.store("p.d.t", &bigquery.Table{})
		w1.RefreshInformationSchema()
	})

	if !waitFor(5*time.Second, func() bool { return calls.Load() > 0 }) {
		close(gate)
		t.Fatal("the refresh did not start")
	}

	onMain(t, w1.Close)
	close(gate)

	waitMain(t, "window 2 refetched", func() bool { return w2.refresh.done > 0 })

	onMain(t, func() {
		if _, ok := w2.Inspector.cached("p.d.t"); ok {
			t.Error("window 2 kept its cached metadata after the refresh")
		}
	})
}

// RefreshInformationSchema refreshes the other windows' catalogs only
// once it is done, and clears the inspector's caches.
func TestRefreshInformationSchemaRefreshesSiblingsAfterAndClearsCache(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, w1.Close)

	var w2 *Shell
	gate := make(chan struct{})
	started := make(chan struct{}, 1)

	onMain(t, func() {
		w2 = w1.NewWindow()
		if w2 == nil {
			t.Error("NewWindow returned nil")

			return
		}

		w1.opts.Live = true
		w1.Inspector.store("p.d.t", &bigquery.Table{})
		w2.Inspector.store("p.d.t", &bigquery.Table{})

		w1.refreshInfoSchema = func(context.Context, []string) (catalog.InfoSchemaRefresh, error) {
			started <- struct{}{}
			<-gate

			return catalog.InfoSchemaRefresh{}, nil
		}

		w1.RefreshInformationSchema()
	})
	defer onMain(t, func() {
		if w2 != nil {
			w2.Close()
		}
	})
	if w2 == nil {
		close(gate)

		return
	}

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(gate)
		t.Fatal("RefreshInformationSchema goroutine did not start")
	}

	// While RefreshInformationSchema is still in flight, sibling refresh must not have run.
	time.Sleep(50 * time.Millisecond)
	onMain(t, func() {
		if w2.refresh.done != 0 {
			t.Errorf("expected sibling w2 refresh deferred until completion, got done=%d", w2.refresh.done)
		}
		if _, ok := w1.Inspector.cached("p.d.t"); !ok {
			t.Error("expected w1 cache still present before completion")
		}
	})

	close(gate)
	waitMain(t, "both windows refreshed after InfoSchema completion", func() bool {
		return w1.refresh.done > 0 && w2.refresh.done > 0
	})

	onMain(t, func() {
		if _, ok := w1.Inspector.cached("p.d.t"); ok {
			t.Error("expected w1.Inspector cache cleared after RefreshInformationSchema")
		}
		if _, ok := w2.Inspector.cached("p.d.t"); ok {
			t.Error("expected w2.Inspector cache cleared after RefreshInformationSchema")
		}
	})
}
