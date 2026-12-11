package app

import (
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
)

// pieceStage is a one-stage plan with n uses of $7, one per substep.
func pieceStage(n int) *plan.Plan {
	var steps []*bigquery.ExplainQueryStep

	for n > 0 {
		k := min(n, plan.MaxSubsteps)
		subs := make([]string, k)

		for i := range subs {
			subs[i] = "f($7)"
		}

		steps = append(steps, &bigquery.ExplainQueryStep{Kind: "FILTER", Substeps: subs})
		n -= k
	}

	return plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{{Id: 0, Name: "S00: Input", Steps: steps}},
	}}})
}

// TestNamesChipBound checks that the Names form makes no chip past
// plan.MaxStagePieces, as the $n form does, with a control at the bound.
func TestNamesChipBound(t *testing.T) {
	for _, n := range []int{plan.MaxStagePieces, plan.MaxStagePieces + 5} {
		p := pieceStage(n)
		st, _ := p.Stage(0)
		sr := NewStepRender(p, nil)
		names, raw := 0, 0

		for i := range st.Steps {
			b, _ := sr.Body(0, i)
			names += len(chips2(b.Names))
			raw += len(chips2(b.Raw))
		}

		if names != min(n, plan.MaxStagePieces) || raw != names {
			t.Errorf("%d uses: %d Names chips, %d $n chips, want %d", n, names, raw, min(n, plan.MaxStagePieces))
		}
	}
}

func chips2(lines [][]StepSeg) []StepSeg {
	var out []StepSeg

	for _, l := range lines {
		for _, s := range l {
			if s.Var != plan.NoVar {
				out = append(out, s)
			}
		}
	}

	return out
}

// TestStageTextCutNote checks the Steps section says when the stage's
// text budget cut it, and stays quiet under the budget.
func TestStageTextCutNote(t *testing.T) {
	for _, over := range []bool{false, true} {
		n := plan.MaxStageBytes / (4 << 10)
		if over {
			n++
		}

		subs := make([]string, n)
		for i := range subs {
			subs[i] = strings.Repeat("a", 4<<10)
		}

		p := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
			QueryPlan: []*bigquery.ExplainQueryStage{{Id: 0, Name: "S00", Steps: []*bigquery.ExplainQueryStep{{Kind: "COMPUTE", Substeps: subs}}}},
		}}})
		st, _ := p.Stage(0)
		rows := section(StageSections(p, st, nil), "Steps")

		if _, ok := rows["Cut"]; ok != over {
			t.Errorf("over %v: cut note %v (%q)", over, ok, rows["Cut"])
		}
	}
}
