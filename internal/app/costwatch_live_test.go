//go:build live

// Live check of the cost-change warning against real bqpls dry runs. It
// sends no query job: bqpls only reads table metadata and dry-runs each
// edit, which BigQuery does not bill. Run with:
//
//	BQUI_LIVE_PROJECT=my-project go test -tags live ./internal/app \
//	  -run TestLiveCostWatch -v -count=1
//
// Every bqpls/queryCost and BQP001 report goes through CostWatcher in
// arrival order, as the window's status bar takes them.

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/editor"
)

const (
	// 2.5 GB, partitioned by day, no required filter.
	liveTrends = "`bigquery-public-data.google_trends.top_terms`"
	// 2.7 TB, partitioned by day, partition filter required.
	livePageviews = "`bigquery-public-data.wikipedia.pageviews_2024`"

	liveCostStepTimeout = 90 * time.Second
	liveCostEvents      = 4096
)

// liveInitResponse matches the page delivery holding the initialize
// response (request id 1).
var liveInitResponse = regexp.MustCompile(`"id":1[,}]`)

// liveCostEvent is one report from bqpls, in arrival order.
type liveCostEvent struct {
	cost    *DocCost
	partURI string
	part    []string
}

type liveCostSession struct {
	t       *testing.T
	b       *editor.Bridge
	events  chan liveCostEvent
	ready   chan struct{}
	version int
	uri     string
	w       CostWatcher
	// sawPendingBound counts offline bounds that arrived while the
	// baseline was a dry run: the case that flashed false jumps.
	sawPendingBound int
}

func newLiveCostSession(t *testing.T, project string) *liveCostSession {
	t.Helper()

	opts := bqconfig.DefaultLSPOptions()
	opts.DefaultProject = project
	opts.BigQueryAPIEnabled = true
	opts.CacheDir = t.TempDir()

	s := &liveCostSession{t: t, events: make(chan liveCostEvent, liveCostEvents), ready: make(chan struct{})}

	work := make(chan func(), 1024)
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })

	go func() {
		for {
			select {
			case fn := <-work:
				fn()
			case <-done:
				return
			}
		}
	}()

	push := func(e liveCostEvent) {
		select {
		case s.events <- e:
		default:
			t.Errorf("more than %d bqpls reports queued", liveCostEvents)
		}
	}

	initSeen := false

	b, err := editor.New(editor.Options{
		LSP:      lsp.ServerOptions{DefaultLSPOptions: opts},
		Schedule: func(fn func()) bool { work <- fn; return true },
		Eval: func(js string) {
			// Eval runs on the work goroutine only.
			if !initSeen && liveInitResponse.MatchString(js) {
				initSeen = true
				close(s.ready)
			}
		},
		OnCost: func(raw json.RawMessage) {
			var c DocCost
			if err := json.Unmarshal(raw, &c); err != nil {
				t.Errorf("queryCost: %v", err)

				return
			}

			push(liveCostEvent{cost: &c})
		},
		OnPartitionFilter: func(uri string, messages []string) {
			push(liveCostEvent{partURI: uri, part: messages})
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = b.Close() })
	s.b = b

	s.send(map[string]any{
		"id": 1, "method": "initialize",
		"params": map[string]any{"processId": nil, "rootUri": nil, "capabilities": map[string]any{}},
	})
	b.Receive(liveAppMsg("ready"))

	select {
	case <-s.ready:
	case <-time.After(liveCostStepTimeout):
		t.Fatal("no initialize response from bqpls")
	}

	s.send(map[string]any{"method": "initialized", "params": map[string]any{}})

	return s
}

func (s *liveCostSession) send(msg map[string]any) {
	msg["jsonrpc"] = "2.0"

	m, err := json.Marshal(msg)
	if err != nil {
		s.t.Fatal(err)
	}

	env, _ := json.Marshal(editor.Envelope{T: "lsp", M: m})
	s.b.Receive(string(env))
}

func liveAppMsg(method string) string {
	m, _ := json.Marshal(method)
	env, _ := json.Marshal(editor.Envelope{T: "app", M: m, P: json.RawMessage(`{"monaco":"live"}`)})

	return string(env)
}

func (s *liveCostSession) open(uri, text string) {
	s.uri, s.version = uri, 1
	s.w.Reset()
	s.send(map[string]any{"method": "textDocument/didOpen", "params": map[string]any{
		"textDocument": map[string]any{"uri": uri, "languageId": "sql", "version": 1, "text": text},
	}})
}

func (s *liveCostSession) edit(text string) {
	s.version++
	s.send(map[string]any{"method": "textDocument/didChange", "params": map[string]any{
		"textDocument":   map[string]any{"uri": s.uri, "version": s.version},
		"contentChanges": []map[string]any{{"text": text}},
	}})
}

// settled reports whether c is the dry run's final word on the version.
func settled(c *DocCost) bool {
	if c.Status == "error" || c.Status == "unavailable" {
		return true
	}

	if len(c.Statements) == 0 {
		return false
	}

	for _, st := range c.Statements {
		if st.Source != costSourceDryRun {
			return false
		}
	}

	return true
}

// await feeds reports to the watcher until the current version's dry run
// settles and, when until is set, until(d) holds. It returns the final
// display and the displays seen on the way, the final one last.
func (s *liveCostSession) await(name string, until func(CostDisplay) bool) (CostDisplay, []CostDisplay) {
	s.t.Helper()

	var (
		seen    []CostDisplay
		d       CostDisplay
		isFinal bool
	)

	deadline := time.After(liveCostStepTimeout)

	for !isFinal || (until != nil && !until(d)) {
		select {
		case e := <-s.events:
			if e.cost != nil {
				c := e.cost
				if !strings.EqualFold(c.URI, s.uri) {
					continue
				}

				pending := isOfflineCost(*c) && s.w.baseBytes > 0 && !s.w.baseOffline
				if pending {
					s.sawPendingBound++
				}

				d = s.w.OnCost(*c)
				if c.Version == s.version && settled(c) {
					isFinal = true
				}

				s.t.Logf("%s: v%d status=%q source=%q bytes=%d errors=%d → %q jump=%v part=%v",
					name, c.Version, c.Status, c.Source, effectiveCostBytes(*c), len(c.Errors), d.Text, d.Jump, d.MissingPartitionFilter)
			} else {
				var ok bool
				if d, ok = s.w.OnPartitionFilter(e.partURI, e.part); !ok {
					continue
				}

				s.t.Logf("%s: BQP001 %d message(s) → %q part=%v", name, len(e.part), d.Text, d.MissingPartitionFilter)
			}

			seen = append(seen, d)
		case <-deadline:
			s.t.Fatalf("%s: no settled dry run for v%d after %v (last %+v)", name, s.version, liveCostStepTimeout, d)
		}
	}

	return d, seen
}

func liveCostProject(t *testing.T) string {
	t.Helper()

	project := os.Getenv("BQUI_LIVE_PROJECT")
	if project == "" {
		t.Skip("BQUI_LIVE_PROJECT not set")
	}

	return project
}

// flickered reports a jump warning shown after a display without one,
// among the displays before a step's dry run settles: the false warning an
// offline bound caused while the dry run was pending. A warning carried
// over from the previous step may clear, never return.
func flickered(ds []CostDisplay) bool {
	cleared := false

	for _, d := range ds {
		if d.Jump && cleared {
			return true
		}

		cleared = cleared || !d.Jump
	}

	return false
}

// TestLiveCostWatchJump edits a pruned query on a day-partitioned table.
// It starts on a day with no data, whose dry run is 0 B, then moves to
// recent days with data. Edits that stay pruned must not warn, even while
// the offline bound stands in for the pending dry run; dropping the filter
// or wrapping the column in a function warns; restoring the filter clears.
func TestLiveCostWatchJump(t *testing.T) {
	s := newLiveCostSession(t, liveCostProject(t))
	sel := "SELECT term, rank FROM " + liveTrends

	daysAgo := func(n int) string {
		return fmt.Sprintf("%s WHERE refresh_date = DATE_SUB(CURRENT_DATE(), INTERVAL %d DAY)\n", sel, n)
	}

	s.open("file:///live/cost-jump.sql", sel+" WHERE refresh_date = '2020-06-01'\n")
	if d, _ := s.await("day with no data", nil); d.Warning {
		t.Fatalf("pruned baseline warns: %+v", d)
	}

	steps := []struct {
		name, sql string
		jump      bool
	}{
		{"filter dropped from 0 B", sel + "\n", true},
		{"recent day", daysAgo(3), false},
		{"another recent day", daysAgo(4), false},
		{"filter dropped", sel + "\n", true},
		{"filter restored", daysAgo(5), false},
		{"column in a function", sel + " WHERE FORMAT_DATE('%F', refresh_date) = '2026-06-03'\n", true},
		{"filter restored again", daysAgo(3), false},
	}

	for _, st := range steps {
		s.edit(st.sql)

		d, seen := s.await(st.name, nil)
		if d.Jump != st.jump || (st.jump && !strings.Contains(d.Text, "→")) {
			t.Fatalf("%s: %+v", st.name, d)
		}

		if flickered(seen[:len(seen)-1]) {
			t.Fatalf("%s: a warning came back after clearing: %+v", st.name, seen)
		}
	}

	t.Logf("offline bounds against a dry-run baseline: %d", s.sawPendingBound)

	if s.sawPendingBound == 0 {
		t.Error("bqpls sent no offline bound while a dry run was pending; the case this test guards was not exercised")
	}
}

// TestLiveCostWatchRequiredFilter drops and restores the filter on a table
// that requires one.
func TestLiveCostWatchRequiredFilter(t *testing.T) {
	s := newLiveCostSession(t, liveCostProject(t))
	sel := "SELECT title, views FROM " + livePageviews + " WHERE "
	filtered := sel + "datehour = TIMESTAMP '2024-06-01 00:00:00' AND wiki = 'en'\n"

	s.open("file:///live/cost-required.sql", filtered)
	if d, _ := s.await("filtered", func(d CostDisplay) bool { return !d.MissingPartitionFilter }); d.Warning {
		t.Fatalf("filtered baseline warns: %+v", d)
	}

	s.edit(sel + "wiki = 'en'\n")
	d, _ := s.await("filter dropped", func(d CostDisplay) bool { return d.MissingPartitionFilter })
	if !d.Warning || !strings.Contains(d.Text, "Partition filter required") {
		t.Fatalf("filter dropped: %+v", d)
	}

	s.edit(filtered)
	d, _ = s.await("filter restored", func(d CostDisplay) bool { return !d.MissingPartitionFilter })
	if d.Warning {
		t.Fatalf("filter restored: %+v", d)
	}
}
