package plan_test

import (
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
)

func TestBug_S1_3_CutTextNegativeLimitEmptyStringPanics(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("plan.CutText(\"\", -1) panicked: %v", r)
		}
	}()
	_ = plan.CutText("", -1)
}

func TestBug_S1_15_QuoteEndEscapedBacktickCorruptsPiecesAndDefs(t *testing.T) {
	// In GoogleSQL, backtick identifiers escape embedded backticks with backslash (`col\`$1`).
	// quoteEnd disables backslash escapes when q == '`', closing early at \` and treating
	// the closing ` as an unclosed quote that swallows the rest of the substep.
	j := &bigquery.Job{
		Statistics: &bigquery.JobStatistics{
			Query: &bigquery.JobStatistics2{
				QueryPlan: []*bigquery.ExplainQueryStage{
					{
						Id:   0,
						Name: "S00: Compute",
						Steps: []*bigquery.ExplainQueryStep{
							{Kind: "COMPUTE", Substeps: []string{"$10 := `col\\`$99`, $20 := 42"}},
						},
					},
				},
			},
		},
	}
	p := plan.FromJob(j)
	sv, ok := p.ParseStage(0)
	if !ok {
		t.Fatal("ParseStage(0) failed")
	}
	for _, pc := range sv.Lines[0][0] {
		if pc.Var == 99 {
			t.Errorf("Pieces falsely extracted $99 from inside backtick identifier `col\\`$99`: %+v", sv.Lines[0][0])
		}
	}
	if _, ok := sv.Defs[20]; !ok {
		t.Fatalf("ParseStage dropped definition of $20 after escaped backtick identifier; got Defs=%+v", sv.Defs)
	}
}

func TestBug_S1_16_TupleUnpackLabelLeakAndDuplicateStageIDCount(t *testing.T) {
	j := &bigquery.Job{
		Statistics: &bigquery.JobStatistics{
			Query: &bigquery.JobStatistics2{
				QueryPlan: []*bigquery.ExplainQueryStage{
					{
						Id:   0,
						Name: "S00: TupleStage",
						Steps: []*bigquery.ExplainQueryStep{
							{Kind: "READ", Substeps: []string{"$1:price, $2:secret_col", "FROM proj.ds.t0"}},
							{Kind: "COMPUTE", Substeps: []string{
								"$9 := { { add($1, 1) }, { $2 } }",
								"{$10, $11} := $9",
							}},
						},
					},
					{
						Id:   1,
						Name: "S01: First",
						Steps: []*bigquery.ExplainQueryStep{
							{Kind: "READ", Substeps: []string{"$3:a", "FROM proj.ds.t1"}},
						},
					},
					{
						Id:   1,
						Name: "S01: DuplicateID",
						Steps: []*bigquery.ExplainQueryStep{
							{Kind: "READ", Substeps: []string{"$4:other", "FROM proj.ds.t2"}},
						},
					},
				},
			},
		},
	}
	p := plan.FromJob(j)
	r := plan.NewResolver(p)

	if lbl := r.Label(0, 10); strings.Contains(lbl, "secret_col") {
		t.Errorf("Label(0, 10) for element 0 of unpacked tuple leaked element 1's column: got %q", lbl)
	}

	lay := p.Layout()
	if lay.Stages()+lay.Dropped != len(p.Stages) {
		t.Fatalf("Layout.Stages()+Dropped = %d+%d (%d), want len(p.Stages)=%d",
			lay.Stages(), lay.Dropped, lay.Stages()+lay.Dropped, len(p.Stages))
	}
}
