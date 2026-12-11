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

		set(catalog.CatalogIndexStatus{Enabled: true})
		s.onCatalogStatus()

		if !objc.Send[bool](row.problem, "isHidden") {
			t.Error("the problem label stays after the failure cleared")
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

		before := len(s.Bar.Recent())
		s.onCatalogStatus()

		if n := len(s.Bar.Recent()); n != before {
			t.Errorf("the same failure posted again: %d messages, then %d", before, n)
		}

		// The test shell is not live, so its health row reads "Offline";
		// the status the row reads is the merged one.
		if svc := app.CatalogHealth(true, s.catalogStatus()); svc.State != app.HealthDegraded {
			t.Errorf("Catalog health = %v %q", svc.State, svc.Detail)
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

func TestTelescopeOpenRefreshesTimes(t *testing.T) {
	s := newReleaseShell(t)

	var (
		mu   sync.Mutex
		ctxs []context.Context
	)

	s.timesHook = func(ctx context.Context) {
		mu.Lock()
		ctxs = append(ctxs, ctx)
		mu.Unlock()
	}
	calls := func() []context.Context {
		mu.Lock()
		defer mu.Unlock()

		return append([]context.Context(nil), ctxs...)
	}
	waitCalls := func(n int) {
		t.Helper()

		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if len(calls()) >= n {
				break
			}
		}

		if got := len(calls()); got != n {
			t.Fatalf("refresh ran %d times, want %d", got, n)
		}
	}

	onMain(t, func() { s.openPicker() })
	waitCalls(1)

	onMain(t, func() {
		w := s.searchWin
		for _, p := range []string{"past:1d", "between:30d-15d orders", "past:7d x"} {
			w.request.Prompt = p
			w.search()
		}

		s.openPicker() // a re-focus, not an open
	})
	time.Sleep(100 * time.Millisecond)
	waitCalls(1)

	onMain(t, func() { s.closePicker() })

	select {
	case <-calls()[0].Done():
	case <-time.After(2 * time.Second):
		t.Fatal("closing Telescope did not cancel the refresh")
	}

	onMain(t, func() { s.openPicker() })
	waitCalls(2)
	onMain(t, func() { s.closePicker() })
}
