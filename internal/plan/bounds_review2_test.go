package plan

import (
	"math"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

func jobOf(stages []*bigquery.ExplainQueryStage, timeline []*bigquery.QueryTimelineSample) *bigquery.Job {
	return &bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: stages, Timeline: timeline}}}
}

// TestTupleList: a list of braced tuples "{$1}, {$2}" holds $1 and $2;
// a brace that closes before the end is no outer pair.
func TestTupleList(t *testing.T) {
	for _, c := range []struct {
		expr string
		i    int
		want string
		ok   bool
	}{
		{"{$1}, {$2}", 0, "$1", true},
		{"{$1}, {$2}", 1, "$2", true},
		{"{ { $290 }, { $140 } }", 1, "$140", true},
		{"{$1}", 0, "$1", true},
		{"$1, $2", 0, "", false},
		{"{$1}, $2", 0, "", false},
		{"{'}', $1}", 1, "$1", true},
	} {
		got, ok := tupleElem(c.expr, c.i)
		if got != c.want || ok != c.ok {
			t.Errorf("tupleElem(%q, %d) = %q, %v; want %q, %v", c.expr, c.i, got, ok, c.want, c.ok)
		}
	}
}

// TestTranslateDepth: call arguments count toward the nesting bound, so
// a 300-deep call keeps its inner part as written instead of recursing
// without limit; a shallow one translates (control).
func TestTranslateDepth(t *testing.T) {
	p := FromJob(jobOf([]*bigquery.ExplainQueryStage{{
		Id: 0, Name: "S00: Deep",
		Steps: []*bigquery.ExplainQueryStep{{Kind: "READ", Substeps: []string{"$1:col", "FROM p.d.t"}}},
	}}, nil))
	r := NewResolver(p)

	deep := strings.Repeat("f(", 300) + "$1" + strings.Repeat(")", 300)
	if got := r.Translate(0, deep, 0); !strings.Contains(got, "$1") || strings.Contains(got, "col") {
		t.Errorf("deep Translate = %.80q…, want the inner part as written", got)
	}

	if got := r.Translate(0, "f(g($1))", 0); got != "f(g(col))" {
		t.Errorf("control: Translate = %q, want f(g(col))", got)
	}
}

// TestNonFiniteGeometry: an infinite or NaN scale or size draws at the
// default scale, or gives the zero minimap; finite values still lay out
// (control).
func TestNonFiniteGeometry(t *testing.T) {
	p := planOf([]int64{0}, []int64{1, 0})

	for _, s := range []float64{math.Inf(1), math.NaN(), -1, 1e300} {
		l := p.LayoutAt(s)
		for id, n := range l.Nodes {
			if math.IsNaN(n.X) || math.IsInf(n.X, 0) || math.IsNaN(n.Y) || math.IsInf(n.Y, 0) {
				t.Errorf("LayoutAt(%v): node %d at (%v, %v)", s, id, n.X, n.Y)
			}
		}

		if math.IsInf(l.Width, 0) || math.IsNaN(l.Width) || l.Width > p.LayoutAt(MaxScale).Width {
			t.Errorf("LayoutAt(%v): width %v", s, l.Width)
		}
	}

	if l, base := p.LayoutAt(2), p.LayoutAt(1); l.Width <= base.Width {
		t.Errorf("control: LayoutAt(2) width %v not above LayoutAt(1) width %v", l.Width, base.Width)
	}

	for _, args := range [][5]float64{
		{math.NaN(), 200, 100, 100, 4},
		{100, math.Inf(1), 100, 100, 4},
		{100, 200, math.Inf(1), 100, 4},
		{100, 200, 100, 100, math.NaN()},
	} {
		if m := NewMinimap(args[0], args[1], args[2], args[3], args[4]); m != (Minimap{}) {
			t.Errorf("NewMinimap%v = %+v, want zero", args, m)
		}
	}

	if m := NewMinimap(400, 200, 100, 100, 4); m.Scale <= 0 || m.Width > 100 {
		t.Errorf("control: NewMinimap = %+v", m)
	}
}

// TestRepeatedStageID: FromJob keeps the first stage of an ID and counts
// the rest, so a table edge goes to the stage that reads the table.
func TestRepeatedStageID(t *testing.T) {
	p := FromJob(jobOf([]*bigquery.ExplainQueryStage{
		{Id: 5, Name: "S05: FirstRead", Steps: []*bigquery.ExplainQueryStep{{Kind: "READ", Substeps: []string{"$1:a", "FROM p.d.first_tbl"}}}},
		{Id: 5, Name: "S05: SecondStage", InputStages: []int64{0}, Steps: []*bigquery.ExplainQueryStep{{Kind: "COMPUTE", Substeps: []string{"$2 := 1"}}}},
		{Id: 0, Name: "S00: Input"},
	}, nil))

	if len(p.Stages) != 2 || p.CutStages != 1 || p.Stages[0].Name != "S05: FirstRead" {
		t.Fatalf("stages %d, cut %d", len(p.Stages), p.CutStages)
	}

	l := p.LayoutAt(1)
	if len(l.Tables) != 1 || len(l.Nodes) != 3 {
		t.Fatalf("tables %+v, nodes %d", l.Tables, len(l.Nodes))
	}

	for _, e := range l.Edges {
		if e.From == TableID(0) && e.To != 5 {
			t.Errorf("table edge to %d, want 5", e.To)
		}
	}

	// Tables of a plan built with repeated IDs follow the stage drawn.
	q := planOf([]int64{2}, []int64{2})
	q.Stages[0].Steps = []Step{{Kind: "READ", Substeps: []string{"$1:a", "FROM p.d.t"}}}
	q.Stages[1].Steps = []Step{{Kind: "READ", Substeps: []string{"$1:a", "FROM p.d.u"}}}

	if tabs, _ := q.Tables(); len(tabs) != 1 || tabs[0].Name != "p.d.u" {
		t.Errorf("repeated-ID tables = %+v, want only the drawn stage's p.d.u", tabs)
	}
}

// TestFromJobPlanCaps: FromJob keeps MaxStages stages, MaxInputs inputs per
// stage and MaxSamples samples, counting what it cuts; one under each
// cap keeps everything (control).
func TestFromJobPlanCaps(t *testing.T) {
	for _, n := range []int{MaxStages, MaxStages + 3} {
		stages := make([]*bigquery.ExplainQueryStage, n)
		for i := range stages {
			stages[i] = &bigquery.ExplainQueryStage{Id: int64(i)}
		}

		stages[0].InputStages = make([]int64, MaxInputs+7)

		samples := make([]*bigquery.QueryTimelineSample, n+MaxSamples-MaxStages)
		for i := range samples {
			samples[i] = &bigquery.QueryTimelineSample{ElapsedMs: int64(i)}
		}

		p := FromJob(jobOf(stages, samples))
		wantCut := n - MaxStages

		if len(p.Stages) != MaxStages || p.CutStages != wantCut || len(p.Timeline) != MaxSamples || p.CutSamples != wantCut {
			t.Errorf("n=%d: %d stages (cut %d), %d samples (cut %d)", n, len(p.Stages), p.CutStages, len(p.Timeline), p.CutSamples)
		}

		if len(p.Stages[0].Inputs) != MaxInputs {
			t.Errorf("n=%d: %d inputs, want %d", n, len(p.Stages[0].Inputs), MaxInputs)
		}
	}
}
