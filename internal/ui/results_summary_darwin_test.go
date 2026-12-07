//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// summaryDDL creates a table without rows: its summary stands where the
// grid would be. A CTAS shows its created rows under a summary line
// instead (TestResultsCTASRowsUnderSummary).
const (
	summaryDDL  = "CREATE OR REPLACE TABLE `bqui-demo.analytics.orders_2026` (x INT64)"
	summaryCTAS = "CREATE OR REPLACE TABLE `bqui-demo.analytics.orders_2026` AS SELECT order_id FROM orders LIMIT 5"
)

// A CREATE TABLE shows its summary where the grid was; the next SELECT
// shows its grid again.
func TestResultsSummaryReplacesGrid(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, summaryDDL)

	onMain(t, func() {
		sum := s.Results.Summary()
		if !sum.Visible || sum.Line != "Created table" || sum.Object != "bqui-demo.analytics.orders_2026" {
			t.Errorf("summary = %+v", sum)
		}

		if !viewHidden(s.Results.Table.Scroll) {
			t.Error("the grid shows for a CREATE TABLE")
		}

		if st := s.Results.StatusText(); !strings.HasPrefix(st, "✓ CREATE TABLE ·") {
			t.Errorf("status = %q", st)
		}

		if items := s.Results.MenuItems(0, ""); items != nil {
			t.Errorf("results menu = %+v", items)
		}

		if note := appkit.StringValue(s.JSON.note); note != jsonStatement {
			t.Errorf("JSON note = %q", note)
		}
	})

	runToEnd(t, s, "SELECT order_id FROM orders LIMIT 2")

	onMain(t, func() {
		if sum := s.Results.Summary(); sum.Visible {
			t.Errorf("summary still shown: %+v", sum)
		}

		if viewHidden(s.Results.Table.Scroll) {
			t.Error("the grid is hidden after a SELECT")
		}

		if note := appkit.StringValue(s.JSON.note); note != jsonBeforeRun {
			t.Errorf("JSON note = %q", note)
		}
	})
}

// An app error over a summary hides it; clearing the error shows it again.
func TestResultsSummaryUnderProblem(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, summaryDDL)

	onMain(t, func() {
		s.Results.ShowProblem(app.Problem{Title: "Something went wrong"})

		if sum := s.Results.Summary(); sum.Visible {
			t.Errorf("summary shown under an app error: %+v", sum)
		}

		s.Results.ClearProblem()

		if sum := s.Results.Summary(); !sum.Visible {
			t.Errorf("summary hidden after the error cleared: %+v", sum)
		}

		s.Results.Reset()

		if sum := s.Results.Summary(); sum.Visible {
			t.Errorf("summary shown after Reset: %+v", sum)
		}
	})
}

// The summary keeps no reference to a released run.
func TestResultsSummaryReleasesRun(t *testing.T) {
	s := newReleaseShell(t)
	ctas := runToEnd(t, s, summaryCTAS)
	runToEnd(t, s, "SELECT order_id FROM orders LIMIT 2")

	if live := stillLive(t, ctas); len(live) > 0 {
		t.Error("the CTAS run is still reachable after the next run")
	}
}

// A CREATE TABLE offers both buttons; Preview opens the table on the
// inspector's Preview tab and keeps the summary; Show in Explorer selects the table,
// which the explorer's dataset listing did not have before. DROP offers
// none, nor does a pane whose host wires no actions.
func TestResultsSummaryButtons(t *testing.T) {
	s := newReleaseShell(t)
	ctas := runToEnd(t, s, summaryDDL)

	onMain(t, func() {
		if sum := s.Results.Summary(); !sum.Preview || !sum.Reveal {
			t.Fatalf("CTAS summary = %+v, want both buttons", sum)
		}

		bare := newResultsPane(s.main)
		keepView(bare.View)
		bare.ShowShared(ctas.run.Value(), nil)

		if sum := bare.Summary(); !sum.Visible || sum.Preview || sum.Reveal {
			t.Errorf("unwired pane summary = %+v, want no buttons", sum)
		}

		bare.Detach()

		if !s.Results.ClickSummary(summaryPreviewTitle) {
			t.Fatal("Preview not clickable")
		}
	})

	waitMain(t, "the inspector's preview", func() bool {
		cur := s.Inspector.Current()
		return cur.Name == "orders_2026" && s.Inspector.Segment() == segPreview && s.Inspector.PreviewPane().Current() != nil
	})

	onMain(t, func() {
		if sum := s.Results.Summary(); !sum.Visible {
			t.Errorf("summary hidden after Preview: %+v", sum)
		}

		if !s.Results.ClickSummary(summaryRevealTitle) {
			t.Fatal("Show in Explorer not clickable")
		}
	})

	waitMain(t, "the explorer's selection", func() bool {
		info, ok := s.Explorer.Model.Info(s.Explorer.Outline.Selected())
		return ok && info.Dataset == "analytics" && info.Name == "orders_2026"
	})

	runToEnd(t, s, "DROP TABLE `bqui-demo.analytics.orders_2026`")

	onMain(t, func() {
		if sum := s.Results.Summary(); !sum.Visible || sum.Line != "Dropped table" || sum.Preview || sum.Reveal {
			t.Errorf("DROP summary = %+v", sum)
		}

		if s.Results.ClickSummary(summaryPreviewTitle) {
			t.Error("Preview clickable after DROP")
		}
	})
}

// A CTAS shows its summary with Load Rows, and JSON says its rows are not
// loaded. Load Rows shows the rows of the table it created under the
// summary as one line, whose Preview button still works; JSON shows the
// rows too.
func TestResultsCTASLoadRows(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, summaryCTAS)

	onMain(t, func() {
		big := s.Results.Summary()
		if !big.Visible || !big.Load || big.Line != "Created table" || !big.Preview || s.Results.SummaryLine().Visible {
			t.Errorf("before Load Rows: summary %+v, line %+v", big, s.Results.SummaryLine())
		}

		if rows, _ := s.Results.LoadedRows(); rows != 0 {
			t.Errorf("before Load Rows: %d rows", rows)
		}

		if note := appkit.StringValue(s.JSON.note); note != jsonNotLoaded {
			t.Errorf("JSON note before Load Rows = %q", note)
		}

		if !s.Results.ClickSummary(summaryLoadTitle) {
			t.Fatal("Load Rows not clickable")
		}
	})

	waitMain(t, "the created rows", func() bool { n, _ := s.Results.LoadedRows(); return n == 5 })

	onMain(t, func() {
		line, big := s.Results.SummaryLine(), s.Results.Summary()
		if !line.Visible || big.Visible || line.Line != "Created table" || !line.Preview || !line.Reveal {
			t.Errorf("summary line %+v, centred summary %+v", line, big)
		}

		if rows, _ := s.Results.LoadedRows(); rows != 5 || viewHidden(s.Results.Table.Scroll) {
			t.Errorf("%d rows, grid hidden %v", rows, viewHidden(s.Results.Table.Scroll))
		}

		if note := appkit.StringValue(s.JSON.note); note == jsonStatement {
			t.Errorf("JSON note = %q for a CTAS with rows", note)
		}

		if !s.Results.ClickSummary(summaryPreviewTitle) {
			t.Error("Preview not clickable on the summary line")
		}
	})
}

// Preview opens the Preview tab once: the tab remembered for other
// objects stays. Show in Explorer drops the object's cached metadata (a
// replaced table must not show its old schema) and reveals a new date
// shard under its collapsed group.
func TestResultsSummaryRevealShardAndTabs(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, "CREATE TABLE `bqui-demo.analytics.daily_20261201` AS SELECT 1 AS x")
	runToEnd(t, s, "CREATE TABLE `bqui-demo.analytics.daily_20261202` AS SELECT 1 AS x")

	const shard = "bqui-demo.analytics.daily_20261202"

	onMain(t, func() {
		s.Inspector.cache.Put(shard, "stale")

		if !s.Results.ClickSummary(summaryRevealTitle) {
			t.Fatal("Show in Explorer not clickable")
		}

		if _, ok := s.Inspector.cached(shard); ok {
			t.Error("Show in Explorer kept the cached metadata")
		}
	})

	waitMain(t, "the shard's selection", func() bool {
		info, ok := s.Explorer.Model.Info(s.Explorer.Outline.Selected())
		return ok && info.Name == "daily_20261202"
	})

	var want int

	onMain(t, func() {
		want = s.Inspector.wantSeg // the reveal opens the Schema tab, as Go to Definition does

		if !s.Results.ClickSummary(summaryPreviewTitle) {
			t.Fatal("Preview not clickable")
		}
	})

	waitMain(t, "the shard's preview", func() bool { return s.Inspector.Segment() == segPreview })

	onMain(t, func() {
		if s.Inspector.wantSeg != want {
			t.Errorf("remembered tab %d after Preview, want %d", s.Inspector.wantSeg, want)
		}
	})
}
