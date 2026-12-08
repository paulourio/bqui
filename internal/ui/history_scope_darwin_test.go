//go:build darwin

package ui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

func hidden(v objc.ID) bool { return objc.Send[bool](v, "isHidden") }

// History lists the open query's runs first: the Runs scope replaced the
// Runs tab.
func TestHistoryRunsScope(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		// Results, JSON, Chart, Lineage, Diags, the two plan tabs, Job info,
		// History: no Runs.
		if got := s.Tabs().SegmentCount(); got != 9 {
			t.Errorf("bottom tabs = %d, want 9", got)
		}

		labels := s.History.ScopeLabels()
		if len(labels) != 3 || labels[1] != "My jobs" || labels[2] != "Project jobs" ||
			!strings.HasPrefix(labels[0], "Runs") {
			t.Errorf("scopes = %q", labels)
		}

		if s.History.Scope() != HistoryScopeRuns || hidden(s.Runs.View) || !hidden(s.History.jobs) {
			t.Errorf("default scope %d: runs visible %v, jobs visible %v",
				s.History.Scope(), !hidden(s.Runs.View), !hidden(s.History.jobs))
		}

		s.History.SetScope(HistoryScopeMine)

		if !hidden(s.Runs.View) || hidden(s.History.jobs) {
			t.Error("My jobs did not switch to the jobs table")
		}

		s.History.SetScope(HistoryScopeRuns)
	})

	for _, c := range []struct {
		name      string
		tab       int
		runsScope bool
	}{
		{"runs", TabHistory, true},
		{"history", TabHistory, false},
		{"json", TabJSON, false},
		{"gone", TabResults, false},
		{"", TabResults, false},
	} {
		if tab, runs := bottomTabFor(c.name); tab != c.tab || runs != c.runsScope {
			t.Errorf("bottomTabFor(%q) = %d, %v, want %d, %v", c.name, tab, runs, c.tab, c.runsScope)
		}
	}
}

// Typing in the Runs search queries the database once per burst, and a
// new load cancels the one in flight.
func TestRunsSearchOneQueryInFlight(t *testing.T) {
	s := newReleaseShell(t)
	p := s.Runs

	var before int

	onMain(t, func() {
		before = p.queries
		for _, q := range []string{"s", "se", "sel", "sele", "selec", "select"} {
			s.History.SetFilter(q)
		}
	})

	time.Sleep(time.Duration(runsFilterDelay*float64(time.Second)) + 500*time.Millisecond)

	var after int

	onMain(t, func() { after = p.queries })

	if after-before != 1 {
		t.Errorf("a burst of 6 keystrokes started %d queries, want 1", after-before)
	}

	var cancelled bool

	onMain(t, func() {
		p.Reload()
		first := p.loading.Done()
		p.Reload()

		select {
		case <-first:
			cancelled = true
		default:
		}
	})

	if !cancelled {
		t.Error("a new load did not cancel the one in flight")
	}

	onMain(t, func() { s.History.SetFilter("") })
}

// A layout saved with the former Runs tab opens History in its Runs scope.
func TestRestoreLegacyRunsTab(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	defer db.Close()

	enc, err := store.EncodeLayout(store.Layout{Windows: []store.WindowLayout{
		{ID: store.FirstWindow, Tab: store.FirstWindow, UI: store.UIState{BottomTab: legacyRunsTab}},
	}})
	if err != nil {
		t.Fatal(err)
	}

	if err = db.SaveLayout(context.Background(), enc); err != nil {
		t.Fatal(err)
	}

	st, err := app.OpenState(app.StateOptions{DB: db})
	if err != nil {
		t.Fatal(err)
	}

	defer st.Close()

	fake := &app.FakeBackend{}

	onMain(t, func() {
		s, serr := NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, State: st,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if serr != nil {
			t.Fatal(serr)
		}

		defer s.Close()

		if s.SelectedTab() != TabHistory || s.History.Scope() != HistoryScopeRuns || hidden(s.Runs.View) {
			t.Errorf("restored tab %d, scope %d, runs hidden %v", s.SelectedTab(), s.History.Scope(), hidden(s.Runs.View))
		}
	})
}
