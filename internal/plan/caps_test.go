package plan

import (
	"strings"
	"testing"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"
)

// capJob is a one-stage job with the given steps.
func capJob(steps ...*bigquery.ExplainQueryStep) *bigquery.Job {
	return &bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{{Id: 0, Name: "S00: Input", Steps: steps}},
	}}}
}

func nSteps(n int) []*bigquery.ExplainQueryStep {
	out := make([]*bigquery.ExplainQueryStep, n)
	for i := range out {
		out[i] = &bigquery.ExplainQueryStep{Kind: "COMPUTE", Substeps: []string{"$1 := 1"}}
	}

	return out
}

func TestFromJobCaps(t *testing.T) {
	t.Parallel()

	for _, n := range []int{MaxSteps, MaxSteps + 1} {
		st := FromJob(capJob(nSteps(n)...)).Stages[0]
		if len(st.Steps) != min(n, MaxSteps) || st.CutSteps != n-min(n, MaxSteps) {
			t.Errorf("%d steps: kept %d, cut %d", n, len(st.Steps), st.CutSteps)
		}
	}

	for _, n := range []int{MaxSubsteps, MaxSubsteps + 1} {
		subs := make([]string, n)
		for i := range subs {
			subs[i] = "x"
		}

		step := FromJob(capJob(&bigquery.ExplainQueryStep{Kind: "READ", Substeps: subs})).Stages[0].Steps[0]
		if len(step.Substeps) != min(n, MaxSubsteps) || step.CutSubsteps != n-min(n, MaxSubsteps) {
			t.Errorf("%d substeps: kept %d, cut %d", n, len(step.Substeps), step.CutSubsteps)
		}
	}

	// A substep exactly at the cap is kept whole; one byte more is cut at
	// the rune boundary before a 3-byte rune straddling the cap.
	exact := strings.Repeat("a", MaxSubstepBytes)
	over := strings.Repeat("a", MaxSubstepBytes-1) + "€" // ends 2 bytes past the cap

	step := FromJob(capJob(&bigquery.ExplainQueryStep{Kind: "READ", Substeps: []string{exact, over}})).Stages[0].Steps[0]
	if step.Substeps[0] != exact {
		t.Errorf("substep at the cap cut to %d bytes", len(step.Substeps[0]))
	}

	want := strings.Repeat("a", MaxSubstepBytes-1) + "…"
	if step.Substeps[1] != want || !utf8.ValidString(step.Substeps[1]) {
		t.Errorf("substep over the cap: %d bytes, valid %v", len(step.Substeps[1]), utf8.ValidString(step.Substeps[1]))
	}
}

func TestFromJobSkipsNegativeStages(t *testing.T) {
	t.Parallel()

	j := capJob()
	j.Statistics.Query.QueryPlan = append(j.Statistics.Query.QueryPlan, &bigquery.ExplainQueryStage{Id: -1, Name: "bad"}, nil)

	if p := FromJob(j); len(p.Stages) != 1 {
		t.Errorf("stages = %d, want the non-negative one", len(p.Stages))
	}
}

func TestCutText(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in    string
		limit int
		want  string
	}{
		{"abc", 3, "abc"},
		{"abcd", 3, "abc…"},
		{"ab€", 3, "ab…"},
		{"€", 0, "…"},
		{"ab$12345", 5, "ab…"},   // never inside a variable
		{"ab$12 x", 5, "ab$12…"}, // control: the cut follows a whole one
		{"ab12345", 5, "ab123…"}, // control: digits without $ cut as text
	}
	for _, c := range cases {
		if got := CutText(c.in, c.limit); got != c.want {
			t.Errorf("CutText(%q, %d) = %q, want %q", c.in, c.limit, got, c.want)
		}
	}
}

// TestCutTextNegativeLimit: CutText of empty text with a negative limit does not panic.
func TestCutTextNegativeLimit(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("CutText(\"\", -1) panicked: %v", r)
		}
	}()
	_ = CutText("", -1)
}
