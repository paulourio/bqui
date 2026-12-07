//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/plan"
)

// TestGraphCallsFinishedPlan shows a finished plan once (as Open Job
// does) whose stages pass the per-update call budget: the stages past it
// get their pills from the read off the main thread, and the "Stages
// calling" note counts every stage.
func TestGraphCallsFinishedPlan(t *testing.T) {
	sub := "$1 := SUM($2), " + strings.Repeat("x", 8<<10-20)
	n := graphCallsBudget/plan.MaxCallScanBytes + 6
	pl := stagePlan(n, 3, func(int, int) string { return sub })

	var g *GraphPane

	onMain(t, func() {
		g = newGraphPane(nil, nil, nil)
		keepView(g.View)
		g.SetPlan(pl)

		if !g.CallsPending() {
			t.Error("no read of the pending stages started")
		}
	})

	waitChart(t, "the pending calls", func() bool { return !g.CallsPending() })

	onMain(t, func() {
		missing := 0

		for _, st := range pl.Stages {
			if len(g.StageCalls(st.ID)) == 0 {
				missing++
			}
		}

		if missing > 0 {
			t.Errorf("%d of %d stages have no calls", missing, n)
		}

		g.PickCall("SUM")

		calling := 0

		for _, st := range pl.Stages {
			if g.Calling(st.ID) {
				calling++
			}
		}

		if calling != n || !strings.Contains(g.CallNote(), "more") {
			t.Errorf("%d of %d stages outlined; note %q", calling, n, g.CallNote())
		}
	})
}
