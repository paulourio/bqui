package plan

import (
	"math"
	"reflect"
	"testing"
)

func TestMetricShare(t *testing.T) {
	t.Parallel()

	p := fixture(t)

	for _, m := range Metrics {
		top := p.MaxOf(m)
		hot := 0

		for _, s := range p.Stages {
			sh := p.Share(m, s)
			if math.IsNaN(sh) || sh < 0 || sh > 1 || sh != ShareOf(m.Of(s), top) {
				t.Errorf("metric %d stage %d: share %v", m, s.ID, sh)
			}

			if sh == 1 {
				hot++
			}
		}

		if top > 0 && hot == 0 {
			t.Errorf("metric %d: no stage at the top", m)
		}
	}

	// S00 writes the most shuffle bytes; no stage spills.
	s00, _ := p.Stage(0)
	if p.Share(MetricShuffle, s00) != 1 || p.MaxOf(MetricSpilled) != 0 || p.Share(MetricSpilled, s00) != 0 {
		t.Errorf("shuffle %v, spilled max %d", p.Share(MetricShuffle, s00), p.MaxOf(MetricSpilled))
	}

	if ShareOf(5, 0) != 0 || ShareOf(-1, 5) != 0 || ShareOf(10, 5) != 1 {
		t.Error("ShareOf bounds")
	}
}

func TestStageCalls(t *testing.T) {
	t.Parallel()

	p := fixture(t)

	cases := map[int64][]string{
		0:  nil,
		2:  {"ARRAY_AGG", "ROW_NUMBER"},
		3:  {"COUNT"},
		4:  {"COUNT"},
		9:  {"ANY_VALUE", "APPROX_QUANTILES", "INNER JOIN"},
		11: {"ANY_VALUE", "COUNT"},
	}
	for id, want := range cases {
		s, _ := p.Stage(id)
		if got := s.Calls(); !reflect.DeepEqual(got, want) {
			t.Errorf("S%d calls = %q, want %q", id, got, want)
		}
	}

	udf := Stage{Steps: []Step{
		{Kind: "USER_DEFINED_FUNCTION", Substeps: []string{"$1 := my_fn($2)"}},
		{Kind: "COMPUTE", Substeps: []string{"$3 := AI.GENERATE($1), $4 := if(equal($1, 1), UNNEST($2), NULL)"}},
	}}
	if got := udf.Calls(); !reflect.DeepEqual(got, []string{"my_fn", "AI.GENERATE"}) {
		t.Errorf("udf calls = %q", got)
	}

	many := Stage{Steps: []Step{{Kind: "AGGREGATE"}}}
	for i := range MaxStageCalls + 1 {
		many.Steps[0].Substeps = append(many.Steps[0].Substeps, "$1 := F"+itoa(i)+"X($2)")
	}

	if n := len(many.Calls()); n != MaxStageCalls {
		t.Errorf("%d calls kept, want %d", n, MaxStageCalls)
	}
}
