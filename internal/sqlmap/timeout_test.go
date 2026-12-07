package sqlmap

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
)

// countdown is a context that expires after a number of Err checks, so a
// test can stop a mapping at a known point without timing.
type countdown struct {
	context.Context

	left int
}

func (c *countdown) Err() error {
	if c.left <= 0 {
		return context.DeadlineExceeded
	}

	c.left--

	return nil
}

// TestMapPlanStopsInsideStage: one stage of many steps still checks the
// time bound between steps; a stage of few steps under the same budget
// finishes (the control).
func TestMapPlanStopsInsideStage(t *testing.T) {
	t.Parallel()

	d := mustIndex(t, "SELECT c0 FROM p.d.t WHERE c0 > 5")

	stage := func(n int) []string {
		steps := []string{"READ: $1:c0 | FROM p.d.t"}
		for range n {
			steps = append(steps, "FILTER: greater($1, 5)")
		}

		return steps
	}

	// Budget: one check before the stage, then one per step.
	if _, err := d.MapPlan(&countdown{Context: t.Context(), left: 5}, mkPlan(stage(200))); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a 200-step stage on a 5-check budget: err %v, want the deadline", err)
	}

	m, err := d.MapPlan(&countdown{Context: t.Context(), left: 5}, mkPlan(stage(2)))
	if err != nil || !strings.Contains(strings.Join(lines(d.SQL, mkPlan(stage(2)), m), "\n"), "Filter") {
		t.Errorf("control, a 2-step stage: err %v", err)
	}
}

// TestMaxBoxes crosses MaxBoxes with a control just under it. A stage is
// mapped while fewer than MaxBoxes boxes were drawn before it, so the
// map overshoots by at most one stage (MaxBoxesPerStage).
func TestMaxBoxes(t *testing.T) {
	t.Parallel()

	const width = 200

	cols := make([]string, 0, width)
	reads := make([]string, 0, width)

	for k := range width {
		cols = append(cols, "c"+strconv.Itoa(k))
		reads = append(reads, "$"+strconv.Itoa(k+1)+":c"+strconv.Itoa(k))
	}

	d := mustIndex(t, "SELECT "+strings.Join(cols, ", ")+" FROM p.d.t")
	stages := func(n int) [][]string {
		ss := make([][]string, n)
		for i := range ss {
			ss[i] = []string{"READ: " + strings.Join(reads, ", ") + " | FROM p.d.t"}
		}

		return ss
	}

	perStage := width + 1 // the columns and the table
	drawn := (MaxBoxes + perStage - 1) / perStage

	m, _ := d.MapPlan(t.Context(), mkPlan(stages(drawn)...))
	if m.Note != "" || len(m.Stage(int64(drawn-1)).Boxes) != perStage {
		t.Errorf("%d stages (control): note %q, last stage %d boxes", drawn, m.Note, len(m.Stage(int64(drawn-1)).Boxes))
	}

	m, _ = d.MapPlan(t.Context(), mkPlan(stages(drawn+1)...))
	if !strings.Contains(m.Note, "Boxes stop at") || len(m.Stage(int64(drawn)).Boxes) != 0 {
		t.Errorf("%d stages: note %q, stage past the cap %d boxes", drawn+1, m.Note, len(m.Stage(int64(drawn)).Boxes))
	}
}
