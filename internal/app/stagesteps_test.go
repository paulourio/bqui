package app

import (
	"strconv"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
)

func planFixture(t testing.TB) *plan.Plan {
	t.Helper()

	var j bigquery.Job
	if err := readFixture("plan.job", &j); err != nil {
		t.Fatal(err)
	}

	return plan.FromJob(&j)
}

// segText concatenates a line's segments.
func segText(line []StepSeg) string {
	var b strings.Builder
	for _, s := range line {
		b.WriteString(s.Text)
	}

	return b.String()
}

// chips lists a line's variables as "$n=text".
func chips(line []StepSeg) []string {
	var out []string

	for _, s := range line {
		if s.Var != plan.NoVar {
			out = append(out, "$"+strconv.Itoa(s.Var)+"="+s.Text)
		}
	}

	return out
}

func stepRows(t *testing.T, p *plan.Plan, id int64) []Detail {
	t.Helper()

	st, ok := p.Stage(id)
	if !ok {
		t.Fatalf("no stage %d", id)
	}

	for _, sec := range StageSections(p, st) {
		if sec.Title == "Steps" {
			return sec.Rows
		}
	}

	t.Fatalf("stage %d has no Steps", id)

	return nil
}

func TestStageSectionsSteps(t *testing.T) {
	p := planFixture(t)
	rows := stepRows(t, p, 9)
	st, _ := p.Stage(9)

	if len(rows) != len(st.Steps) {
		t.Fatalf("%d step rows, want %d", len(rows), len(st.Steps))
	}

	for i, r := range rows {
		step := st.Steps[i]
		if r.Key != StepKey(step.Kind) || r.KeyTip != StepHelp(step.Kind) || r.Step == nil {
			t.Errorf("row %d: key %q tip %q", i, r.Key, r.KeyTip)

			continue
		}

		if r.Value != strings.Join(step.Substeps, "\n") || r.Step.Text(false) != r.Value {
			t.Errorf("row %d: value %q, raw text %q", i, r.Value, r.Step.Text(false))
		}
	}

	// The second JOIN: "$302 := $1, $303 := $2, {$301, $300} := $439".
	join := rows[7].Step
	if got := segText(join.Names[0]); got != "word, word_count, {$301, ARRAY_AGG($190 ORDER BY $192 ASC LIMIT 5)} := $439" {
		t.Errorf("JOIN names = %q", got)
	}

	if got := segText(join.Names[1]); got != "INNER HASH JOIN EACH  WITH ALL  ON corpus = $301" {
		t.Errorf("JOIN condition names = %q", got)
	}

	// The keywords are coloured as SQL; the chips are not.
	kw := false

	for _, s := range join.Raw[1] {
		if s.Text == "INNER" && s.Kind == SQLKeyword && s.Var == plan.NoVar {
			kw = true
		}
	}

	if !kw {
		t.Errorf("JOIN condition not highlighted: %+v", join.Raw[1])
	}

	read := rows[0].Step
	if got := chips(read.Names[0]); strings.Join(got, " ") != "$1=word $2=word_count $3=corpus" {
		t.Errorf("READ chips = %v", got)
	}

	// S03: "GROUP BY $330 := $320" and "$170 := COUNT($321)" collapse.
	agg := stepRows(t, p, 3)[1].Step
	if got := segText(agg.Names[0]) + " | " + segText(agg.Names[1]); got != "GROUP BY word | COUNT(corpus)" {
		t.Errorf("S03 AGGREGATE names = %q", got)
	}

	if agg.Order[20] != 0 || len(agg.Tips) == 0 {
		t.Errorf("order %v tips %d", agg.Order[20], len(agg.Tips))
	}
}

func TestVarTips(t *testing.T) {
	p := planFixture(t)

	tip := func(stage int64, step, v int) VarTip {
		t.Helper()

		b := stepRows(t, p, stage)[step].Step
		if b == nil {
			t.Fatalf("S%d step %d has no body", stage, step)
		}

		return b.Tips[v]
	}

	cases := []struct {
		stage     int64
		step, v   int
		names, rw string
	}{
		{
			0, 0, 20, "$20: word, READ in S00 from bigquery-public-data.samples.shakespeare",
			"$20 = word\n$20: word, READ in S00 from bigquery-public-data.samples.shakespeare",
		},
		{
			2, 0, 20, "$20: read in S02 from S00 (__stage00_output)\n$20: word, READ in S00 from bigquery-public-data.samples.shakespeare",
			"$20 = word\n$20: read in S02 from S00 (__stage00_output)\n$20: word, READ in S00 from bigquery-public-data.samples.shakespeare",
		},
		{
			9, 8, 302, "$302 := $1, JOIN in S09\n$1: word, READ in S09 from bigquery-public-data.samples.shakespeare",
			"$302 = word\n$302 := $1, JOIN in S09\n$1: word, READ in S09 from bigquery-public-data.samples.shakespeare",
		},
		{
			3, 1, 170, "$170 := COUNT($321), AGGREGATE in S03",
			"$170 = COUNT(corpus)\n$170 := COUNT($321), AGGREGATE in S03",
		},
		{
			13, 2, 420, "$420: not defined in S0D, and the plan does not say where it comes from.",
			"$420: not defined in S0D, and the plan does not say where it comes from.",
		},
		{
			2, 1, 254, "$254: read in S02 from __BROADCAST0\nThe plan does not describe __BROADCAST0.",
			"$254: read in S02 from __BROADCAST0\nThe plan does not describe __BROADCAST0.",
		},
		{
			1, 1, 310, "$310 := $10, AGGREGATE in S01, GROUP BY key\n$10: word, READ in S01 from bigquery-public-data.samples.shakespeare",
			"$310 = word\n$310 := $10, AGGREGATE in S01, GROUP BY key\n$10: word, READ in S01 from bigquery-public-data.samples.shakespeare",
		},
	}
	for _, c := range cases {
		got := tip(c.stage, c.step, c.v)
		if got.Names != c.names || got.Raw != c.rw {
			t.Errorf("S%d $%d tips:\nnames %q\nwant  %q\nraw   %q\nwant  %q", c.stage, c.v, got.Names, c.names, got.Raw, c.rw)
		}
	}

	// $301: element 1 of $439, followed into S07's tuple.
	if got := tip(9, 8, 301).Names; !strings.HasPrefix(got, "$301: element 1 of $439, JOIN in S09\n$439: read in S09 from S07 (__stage07_output)\n$439 := { { $290 }, { $140 } }, BUILD_JOIN_TABLE in S07") {
		t.Errorf("$301 tip = %q", got)
	}
}

func TestStepHelpUnknown(t *testing.T) {
	if StepHelp("NEW_KIND") != "A step BigQuery does not document." || StepHelp("READ") == StepHelp("NEW_KIND") {
		t.Error("StepHelp")
	}
}

func TestStepSectionCuts(t *testing.T) {
	steps := make([]*bigquery.ExplainQueryStep, plan.MaxSteps+1)
	for i := range steps {
		steps[i] = &bigquery.ExplainQueryStep{Kind: "COMPUTE", Substeps: []string{"$1 := 1"}}
	}

	subs := make([]string, plan.MaxSubsteps+3)
	for i := range subs {
		subs[i] = "$2 := 2"
	}

	steps[0].Substeps = subs

	p := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{{Id: 0, Name: "S00: Input", Steps: steps}},
	}}})
	rows := stepRows(t, p, 0)

	if len(rows) != plan.MaxSteps+1 || rows[plan.MaxSteps].Value != "1 more steps not shown" {
		t.Errorf("%d rows, last %+v", len(rows), rows[len(rows)-1])
	}

	if rows[0].Step.Cut != "3 more substeps not shown" || rows[1].Step.Cut != "" {
		t.Errorf("substep cut %q, control %q", rows[0].Step.Cut, rows[1].Step.Cut)
	}
}

// BenchmarkStageSectionsAtCaps renders a stage at the step, substep and
// variable caps: the stage panel builds it on the main thread.
func BenchmarkStageSectionsAtCaps(b *testing.B) {
	steps := make([]*bigquery.ExplainQueryStep, plan.MaxSteps)

	for i := range steps {
		subs := make([]string, plan.MaxSubsteps)
		for j := range subs {
			v := i*plan.MaxSubsteps + j
			subs[j] = "$" + strconv.Itoa(v+1) + " := SUM($" + strconv.Itoa(v) + ")"
		}

		steps[i] = &bigquery.ExplainQueryStep{Kind: "AGGREGATE", Substeps: subs}
	}

	p := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{{Id: 0, Name: "S00: Input", Steps: steps}},
	}}})
	st, _ := p.Stage(0)

	b.ResetTimer()

	for range b.N {
		StageSections(p, st)
	}
}
