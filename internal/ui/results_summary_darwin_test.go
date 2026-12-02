//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

const summaryCTAS = "CREATE OR REPLACE TABLE `bqui-demo.analytics.orders_2026` AS SELECT 1 AS x"

// A CTAS shows its summary where the grid was; the next SELECT shows its
// grid again.
func TestResultsSummaryReplacesGrid(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, summaryCTAS)

	onMain(t, func() {
		sum := s.Results.Summary()
		if !sum.Visible || sum.Line != "Created table" || sum.Object != "bqui-demo.analytics.orders_2026" {
			t.Errorf("summary = %+v", sum)
		}

		if !viewHidden(s.Results.Table.Scroll) {
			t.Error("the grid shows for a CTAS")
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
	runToEnd(t, s, summaryCTAS)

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
