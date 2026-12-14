package plan

import (
	"strconv"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// hopVars lists an explanation's hops as "S09 $302" strings.
func hopVars(e Explanation) []string {
	out := make([]string, len(e.Hops))
	for i, h := range e.Hops {
		out[i] = h.Name + " $" + strconv.Itoa(h.Def.Var)
	}

	return out
}

func TestExplainFixture(t *testing.T) {
	t.Parallel()

	r := NewResolver(fixture(t))

	cases := []struct {
		stage int64
		v     int
		end   End
		hops  int
		last  string
	}{
		{0, 20, EndDefined, 1, "S00 $20"},
		{2, 20, EndDefined, 2, "S00 $20"},
		{9, 302, EndDefined, 2, "S09 $1"},
		// $301 is element 0 of $439, read from S07, where $439 := { {
		// $290 }, { $140 } }; $290 comes from S06's GROUP BY $290 := $280,
		// read from S02, whose $280 := $191 names a variable S02 never
		// defines.
		{9, 301, EndUndefined, 7, "S02 $280"},
		{13, 420, EndUndefined, 0, ""},
		{2, 254, EndInternal, 1, "S02 $254"},
	}
	for _, c := range cases {
		e := r.Explain(c.stage, c.v)
		hv := hopVars(e)

		last := ""
		if len(hv) > 0 {
			last = hv[len(hv)-1]
		}

		if e.End != c.end || len(e.Hops) != c.hops || last != c.last {
			t.Errorf("Explain(%d, $%d) = end %d, hops %v; want end %d, %d hops ending %q", c.stage, c.v, e.End, hv, c.end, c.hops, c.last)
		}
	}

	e := r.Explain(9, 301)
	if e.Hops[2].Def.Kind != DefExpr || e.Hops[2].Name != "S07" || e.Hops[2].Def.Var != 439 {
		t.Errorf("$301's tuple hop = %+v", e.Hops[2])
	}

	if e.At != 2 || e.AtVar != 191 {
		t.Errorf("$301 ends at stage %d $%d", e.At, e.AtVar)
	}
}

// chain is a plan of n stages, each reading $1 from the one before; the
// first reads it from a table.
func chain(n int) *Plan {
	p := &Plan{byID: make(map[int64]int)}

	for i := range n {
		read := Step{Kind: "READ", Substeps: []string{"$1:word", "FROM a.b.c"}}

		var in []int64

		if i > 0 {
			read.Substeps = []string{"$1", "FROM __stage" + hex2(i-1) + "_output"}
			in = []int64{int64(i - 1)}
		}

		write := Step{Kind: "WRITE", Substeps: []string{"$1", "TO __stage" + hex2(i) + "_output"}}
		p.byID[int64(i)] = i
		p.Stages = append(p.Stages, Stage{ID: int64(i), Name: "S" + hex2(i) + ": X", Inputs: in, Steps: []Step{read, write}})
	}

	return p
}

func hex2(i int) string {
	s := strconv.FormatInt(int64(i), 16)
	if len(s) < 2 {
		s = "0" + s
	}

	return s
}

func TestExplainHopCap(t *testing.T) {
	t.Parallel()

	for _, n := range []int{MaxHops, MaxHops + 1} {
		p := chain(n)
		e := NewResolver(p).Explain(int64(n-1), 1)

		want := EndDefined
		if n > MaxHops {
			want = EndCut
		}

		if e.End != want {
			t.Errorf("%d-stage chain: end %d, want %d (%d hops)", n, e.End, want, len(e.Hops))
		}
	}
}

func TestExplainCycle(t *testing.T) {
	t.Parallel()

	p := &Plan{byID: map[int64]int{0: 0, 1: 1}, Stages: []Stage{
		{ID: 0, Name: "S00: A", Inputs: []int64{1}, Steps: []Step{
			{Kind: "READ", Substeps: []string{"$1", "FROM __stage01_output"}},
			{Kind: "WRITE", Substeps: []string{"$1", "TO __stage00_output"}},
		}},
		{ID: 1, Name: "S01: B", Inputs: []int64{0}, Steps: []Step{
			{Kind: "READ", Substeps: []string{"$1", "FROM __stage00_output"}},
			{Kind: "WRITE", Substeps: []string{"$1", "TO __stage01_output"}},
		}},
	}}

	if e := NewResolver(p).Explain(0, 1); e.End != EndCut || len(e.Hops) != 2 {
		t.Errorf("cycle: end %d, hops %v", e.End, hopVars(e))
	}

	if l := NewResolver(p).Label(0, 1); l != "" {
		t.Errorf("cycle label = %q", l)
	}
}

func TestExplainHexOutput(t *testing.T) {
	t.Parallel()

	// Stage 10 writes nothing; the reader names its output by hex number.
	mk := func(inputs []int64) *Plan {
		return &Plan{byID: map[int64]int{10: 0, 11: 1}, Stages: []Stage{
			{ID: 10, Name: "S0A: A", Steps: []Step{{Kind: "READ", Substeps: []string{"$5:corpus", "FROM a.b.c"}}}},
			{ID: 11, Name: "S0B: B", Inputs: inputs, Steps: []Step{{Kind: "READ", Substeps: []string{"$5", "FROM __stage0A_output"}}}},
		}}
	}

	if e := NewResolver(mk([]int64{10})).Explain(11, 5); e.End != EndDefined || len(e.Hops) != 2 {
		t.Errorf("hex output among inputs: end %d, hops %v", e.End, hopVars(e))
	}

	if e := NewResolver(mk(nil)).Explain(11, 5); e.End != EndInternal || len(e.Hops) != 1 {
		t.Errorf("hex output not an input: end %d, hops %v", e.End, hopVars(e))
	}
}

func TestExplainNotWrittenAndCut(t *testing.T) {
	t.Parallel()

	p := &Plan{byID: map[int64]int{0: 0, 1: 1}, Stages: []Stage{
		{ID: 0, Name: "S00: A", Steps: []Step{{Kind: "WRITE", Substeps: []string{"$1", "TO __stage00_output"}}}},
		{ID: 1, Name: "S01: B", Inputs: []int64{0}, Steps: []Step{{Kind: "READ", Substeps: []string{"$1", "FROM __stage00_output"}}}},
	}}

	if e := NewResolver(p).Explain(1, 1); e.End != EndNotWritten || e.At != 0 {
		t.Errorf("not written: end %d at %d", e.End, e.At)
	}

	r := NewResolver(p)
	sv, _ := r.Stage(0)
	sv.Cut.Defs = 1

	if e := r.Explain(1, 1); e.End != EndCut {
		t.Errorf("cut stage: end %d", e.End)
	}
}

func TestLabelFixture(t *testing.T) {
	t.Parallel()

	r := NewResolver(fixture(t))

	cases := []struct {
		stage int64
		v     int
		want  string
	}{
		{0, 22, "corpus"},
		{2, 20, "word"},  // a stage read
		{9, 302, "word"}, // an alias
		{3, 170, "COUNT(corpus)"},
		{4, 150, "COUNT(corpus)"}, // SUM_OF_COUNTS finishes S03's COUNT
		{9, 110, "word"},          // if(equal($130, 1), $353, NULL) is $353
		{13, 420, ""},
		{2, 254, ""},
	}
	for _, c := range cases {
		if got := r.Label(c.stage, c.v); got != c.want {
			t.Errorf("Label(%d, $%d) = %q, want %q", c.stage, c.v, got, c.want)
		}
	}
}

func TestTranslateRules(t *testing.T) {
	t.Parallel()

	p := oneStage(
		Step{Kind: "READ", Substeps: []string{"$1:word, $2:n", "FROM a.b.c"}},
		Step{Kind: "AGGREGATE", Substeps: []string{
			"$3 := SHARD_ARRAY_AGG($1)", "$4 := ROOT_ARRAY_AGG($3)", "$5 := SUM($2)", "$6 := SUM($5)",
			"$7 := APPROX_QUANTILES_SHARD($2, 4)", "$8 := APPROX_QUANTILES_ROOT($7, 4)",
			"$9 := CONCAT($1, $1, $1, $1, $1, $1, $1, $1, $1, $1)", "$10 := f($99)",
		}},
	)
	r := NewResolver(p)

	for v, want := range map[int]string{
		3: "ARRAY_AGG(word)", 4: "ARRAY_AGG(word)", 5: "SUM(n)", 6: "SUM(n)",
		7: "APPROX_QUANTILES(n, 4)", 8: "APPROX_QUANTILES(n, 4)", 9: "", 10: "f($99)",
	} {
		if got := r.Label(0, v); got != want {
			t.Errorf("Label($%d) = %q, want %q", v, got, want)
		}
	}
}

func TestVarOrder(t *testing.T) {
	t.Parallel()

	o := NewResolver(fixture(t)).VarOrder()
	if o[20] != 0 || o[21] != 1 || o[22] != 2 || o[10] != 3 {
		t.Errorf("order = %v", o)
	}

	big := oneStage(Step{Kind: "FILTER", Substeps: func() []string {
		out := make([]string, MaxSubsteps)
		for i := range out {
			out[i] = ""
			for k := range 17 {
				out[i] += "$" + strconv.Itoa(i*17+k+1) + " "
			}
		}

		return out
	}()})

	if n := len(NewResolver(big).VarOrder()); n < maxOrderVars || n > maxOrderVars+17 {
		t.Errorf("capped order has %d variables", n)
	}
}

// TestTupleUnpackLabelAndRepeatedStageID: an element of an unpacked tuple is labelled with its own
// column only, and a layout counts a repeated stage ID once.
func TestTupleUnpackLabelAndRepeatedStageID(t *testing.T) {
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
	p := FromJob(j)
	r := NewResolver(p)

	if lbl := r.Label(0, 10); strings.Contains(lbl, "secret_col") {
		t.Errorf("Label(0, 10) for element 0 of unpacked tuple leaked element 1's column: got %q", lbl)
	}

	lay := p.Layout()
	if lay.Stages()+lay.Dropped != len(p.Stages) {
		t.Fatalf("Layout.Stages()+Dropped = %d+%d (%d), want len(p.Stages)=%d",
			lay.Stages(), lay.Dropped, lay.Stages()+lay.Dropped, len(p.Stages))
	}
}
