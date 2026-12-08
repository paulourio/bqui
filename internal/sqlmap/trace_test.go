package sqlmap

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
)

// mkPlan builds a plan from stages given as "kind: substep | substep"
// lines, one slice per stage; stage i is named "Snn: Test".
func mkPlan(stages ...[]string) *plan.Plan {
	var qp []*bigquery.ExplainQueryStage

	for i, steps := range stages {
		s := &bigquery.ExplainQueryStage{Id: int64(i), Name: fmt.Sprintf("S%02X: Test", i)}
		if i > 0 {
			s.InputStages = []int64{int64(i - 1)}
		}

		for _, st := range steps {
			kind, subs, _ := strings.Cut(st, ": ")
			s.Steps = append(s.Steps, &bigquery.ExplainQueryStep{Kind: kind, Substeps: strings.Split(subs, " | ")})
		}

		qp = append(qp, s)
	}

	return plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: qp}}})
}

func fixturePlan(t testing.TB) *plan.Plan {
	t.Helper()

	c := loadCase(t, "testdata/corpus/c01-fixture.json")

	return c.plan()
}

func newT(p *plan.Plan) *tracer { return newTracer(plan.NewResolver(p), nil) }

func TestTraceFixture(t *testing.T) {
	t.Parallel()

	tr := newT(fixturePlan(t))

	for _, c := range []struct {
		stage int64
		v     int
		cols  []string
		agg   string
		pass  bool
		dist  bool
	}{
		{0, 20, []string{"word"}, "", false, false},
		{9, 302, []string{"word"}, "", false, false},
		{9, 303, []string{"word_count"}, "", false, false},
		{9, 111, []string{"word_count"}, "", false, true}, // grouping-flag wrapper
		{9, 101, []string{"word_count"}, "APPROX_QUANTILES", false, false},
		{10, 91, []string{"word_count"}, "APPROX_QUANTILES", false, true}, // ROOT finishes SHARD (its argument went through the wrapper)
		{3, 170, []string{"corpus"}, "COUNT", false, false},
		{4, 150, []string{"corpus"}, "COUNT", false, false}, // SUM_OF_COUNTS finishes COUNT
		{6, 140, nil, "ARRAY_AGG", false, false},            // ROOT_ARRAY_AGG over SHARD_ARRAY_AGG
		{9, 100, nil, "ARRAY_AGG", true, false},             // ANY_VALUE carrying ARRAY_AGG
		{9, 353, []string{"word"}, "", false, false},        // unpacked from S08's tuple
	} {
		got := tr.trace(c.stage, c.v)

		agg, pass := "", false
		if got.Agg != nil {
			agg, pass = got.Agg.Name, got.Agg.PassThrough
		}

		if !slices.Equal(got.Cols, c.cols) || agg != c.agg || pass != c.pass || got.Distinct != c.dist {
			t.Errorf("S%02X $%d = %+v (agg %q pass %v), want cols %q agg %q pass %v distinct %v",
				c.stage, c.v, got, agg, pass, c.cols, c.agg, c.pass, c.dist)
		}
	}

	if o := tr.trace(4, 150).Agg; o.Stage != 3 || o.Var != 170 {
		t.Errorf("COUNT's origin = S%02X $%d, want S03 $170", o.Stage, o.Var)
	}
}

// TestTraceFlagControl: an IF whose test reads a real column is the
// user's, not a grouping flag.
func TestTraceFlagControl(t *testing.T) {
	t.Parallel()

	p := mkPlan([]string{
		"READ: $1:a, $2:b, $3:flag | FROM p.d.t",
		"COMPUTE: $10 := if(equal($3, 1), $1, NULL) | $11 := if(equal($99, 1), $2, NULL)",
	})
	tr := newT(p)

	if got := tr.trace(0, 10); !slices.Equal(got.Cols, []string{"a", "flag"}) || got.Distinct {
		t.Errorf("user IF = %+v", got)
	}

	if got := tr.trace(0, 11); !slices.Equal(got.Cols, []string{"b"}) || !got.Distinct {
		t.Errorf("flag wrapper = %+v", got)
	}
}

func TestTraceWindowAndUndef(t *testing.T) {
	t.Parallel()

	p := mkPlan([]string{
		"READ: $1:corpus, $2:word_count | FROM p.d.t",
		"READ: $90 | FROM __BROADCAST0",
		"ANALYTIC_FUNCTION: $10 := ROW_NUMBER() OVER (PARTITION BY $1 ORDER BY $2 DESC)",
		"COMPUTE: $20 := coalesce($1, $99) | $21 := coalesce($1, $90)",
	})
	tr := newT(p)

	w := tr.trace(0, 10)
	if w.Window == nil || !w.Window.PartTraced || !w.Window.OrderTraced ||
		len(w.Window.PartCols) != 1 || !slices.Equal(w.Window.PartCols[0], []string{"corpus"}) ||
		len(w.Window.OrderCols) != 1 || !slices.Equal(w.Window.OrderCols[0], []string{"word_count"}) {
		t.Errorf("window trace = %+v", w.Window)
	}

	if u := tr.trace(0, 20); u.Complete || !u.Undef || !slices.Equal(u.Cols, []string{"corpus"}) {
		t.Errorf("undef trace = %+v", u)
	}

	if internal := tr.trace(0, 21); internal.Complete || internal.Undef {
		t.Errorf("internal trace unexpectedly Undef: %+v", internal)
	}
}

// TestTraceBounds crosses MaxTraceDepth and MaxTraceCols with controls.
func TestTraceBounds(t *testing.T) {
	t.Parallel()

	// $1 := f($2), …, $n := f($n+1), $n+1 read from a table: n+1 nested
	// traces.
	chain := func(n int) *plan.Plan {
		defs := make([]string, 0, n)
		for k := 1; k <= n; k++ {
			defs = append(defs, fmt.Sprintf("$%d := f($%d)", k, k+1))
		}

		return mkPlan([]string{fmt.Sprintf("READ: $%d:c | FROM p.d.t", n+1), "COMPUTE: " + strings.Join(defs, " | ")})
	}

	if got := newT(chain(MaxTraceDepth-1)).trace(0, 1); !got.Complete {
		t.Errorf("depth at the bound: %+v", got)
	}

	if got := newT(chain(MaxTraceDepth)).trace(0, 1); got.Complete {
		t.Errorf("depth over the bound: %+v", got)
	}

	wide := func(n int) *plan.Plan {
		reads := make([]string, 0, n)
		args := make([]string, 0, n)

		for k := range n {
			reads = append(reads, fmt.Sprintf("$%d:c%d", k+2, k))
			args = append(args, fmt.Sprintf("$%d", k+2))
		}

		return mkPlan([]string{"READ: " + strings.Join(reads, ", ") + " | FROM p.d.t", "COMPUTE: $1 := f(" + strings.Join(args, ", ") + ")"})
	}

	if got := newT(wide(MaxTraceCols)).trace(0, 1); !got.Complete || len(got.Cols) != MaxTraceCols {
		t.Errorf("columns at the bound: complete %v, %d columns", got.Complete, len(got.Cols))
	}

	if got := newT(wide(MaxTraceCols+1)).trace(0, 1); got.Complete || len(got.Cols) != MaxTraceCols {
		t.Errorf("columns over the bound: complete %v, %d columns", got.Complete, len(got.Cols))
	}
}

func TestNormAgg(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"SHARD_ARRAY_AGG": "ARRAY_AGG", "ROOT_ARRAY_AGG": "ARRAY_AGG", "APPROX_QUANTILES_SHARD": "APPROX_QUANTILES",
		"APPROX_QUANTILES_ROOT": "APPROX_QUANTILES", "SUM_OF_COUNTS": "COUNT", "SUM": "SUM", "HLL_COUNT_MERGE": "HLL_COUNT",
	} {
		if got, _ := normAgg(in); got != want {
			t.Errorf("normAgg(%s) = %s, want %s", in, got, want)
		}
	}
}

// TestBuildNotes covers the statements Build refuses and the plans it
// has nothing to map.
func TestBuildNotes(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	if m, err := Build(ctx, "SELECT 1; SELECT 2", fixturePlan(t)); err == nil || m.Note != NoteNotOne {
		t.Errorf("script: %v %q", err, m.Note)
	}

	if m, err := Build(ctx, "SELEC", nil); err == nil || m.Note != NoteParse {
		t.Errorf("parse: %v %q", err, m.Note)
	}

	if m, err := Build(ctx, strings.Repeat(" ", MaxSQLBytes+1), nil); err == nil || m.Note != NoteTooLarge {
		t.Errorf("too large: %v %q", err, m.Note)
	}

	m, err := Build(ctx, fixtureSQL, nil)
	if err != nil || m.Note != "" || len(m.Stage(0).Boxes) != 0 {
		t.Errorf("nil plan: %v %+v", err, m)
	}

	if got := (*Map)(nil).Stage(3); len(got.Boxes) != 0 {
		t.Errorf("nil map: %+v", got)
	}

	d, err := Index(columns(MaxIndexNodes))
	if err != nil || d.Cut != CutNodes {
		t.Fatalf("cut index: %v %v", err, d.Cut)
	}

	if m, _ := d.MapPlan(ctx, fixturePlan(t)); !strings.Contains(m.Note, "syntax nodes") {
		t.Errorf("cut note = %q", m.Note)
	}
}

// TestUTF16 checks the UTF-16 offsets after multi-byte runes: é and ☃ are
// one unit each, 😀 is two.
func TestUTF16(t *testing.T) {
	t.Parallel()

	c := loadCase(t, "testdata/corpus/c29-utf8.json")
	p := c.plan()

	m, err := Build(t.Context(), c.SQL, p)
	if err != nil {
		t.Fatal(err)
	}

	boxes := m.Stage(0).Boxes
	if len(boxes) == 0 {
		t.Fatal("no boxes")
	}

	for _, b := range boxes {
		pre := []rune(c.SQL[:b.Start])
		in := []rune(c.SQL[b.Start:b.End])
		units := func(rs []rune) int32 {
			var n int32
			for _, r := range rs {
				n++
				if r >= 0x10000 {
					n++
				}
			}

			return n
		}

		if b.Start16 != units(pre) || b.End16-b.Start16 != units(in) {
			t.Errorf("box %q: utf16 [%d,%d), want [%d,%d)", c.SQL[b.Start:b.End], b.Start16, b.End16, units(pre), units(pre)+units(in))
		}
	}
}

// TestBoxBounds crosses MaxBoxesPerStage and MaxMapStages with controls.
func TestBoxBounds(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	// One stage reading n columns that the statement names once each.
	wide := func(n int) (string, *plan.Plan) {
		cols := make([]string, 0, n)
		reads := make([]string, 0, n)

		for k := range n {
			cols = append(cols, fmt.Sprintf("c%d", k))
			reads = append(reads, fmt.Sprintf("$%d:c%d", k+1, k))
		}

		return "SELECT " + strings.Join(cols, ", ") + " FROM p.d.t", mkPlan([]string{"READ: " + strings.Join(reads, ", ") + " | FROM p.d.t"})
	}

	// n columns plus the table make n+1 boxes.
	for _, c := range []struct{ n, more int }{{MaxBoxesPerStage - 1, 0}, {MaxBoxesPerStage, 1}} {
		sql, p := wide(c.n)

		m, err := Build(ctx, sql, p)
		if err != nil {
			t.Fatal(err)
		}

		if sb := m.Stage(0); len(sb.Boxes) != MaxBoxesPerStage || sb.More != c.more {
			t.Errorf("%d columns: %d boxes, %d more, want %d and %d", c.n, len(sb.Boxes), sb.More, MaxBoxesPerStage, c.more)
		}
	}

	stages := func(n int) *plan.Plan {
		ss := make([][]string, n)
		for i := range ss {
			ss[i] = []string{"READ: $1:c0 | FROM p.d.t"}
		}

		return mkPlan(ss...)
	}

	d := mustIndex(t, "SELECT c0 FROM p.d.t")

	m, _ := d.MapPlan(ctx, stages(MaxMapStages))
	if m.Note != "" || len(m.Stage(MaxMapStages-1).Boxes) == 0 {
		t.Errorf("stages at the bound: note %q", m.Note)
	}

	m, _ = d.MapPlan(ctx, stages(MaxMapStages+1))
	if !strings.Contains(m.Note, "first 2000 stages") || len(m.Stage(MaxMapStages).Boxes) != 0 {
		t.Errorf("stages over the bound: note %q", m.Note)
	}
}

func FuzzMatch(f *testing.F) {
	f.Add(0, "READ: $1:word, $2:corpus | FROM bigquery-public-data.samples.shakespeare")
	f.Add(1, "AGGREGATE: GROUP BY $3 := $1 | $4 := COUNT($2)")
	f.Add(2, "FILTER: greater($1, 30)")
	f.Add(3, "JOIN: $5 := $1 | INNER HASH JOIN EACH WITH ALL ON $1 = $2")
	f.Add(4, "SORT: $1 DESC LIMIT 5")

	sqls := []string{fixtureSQL}

	for _, name := range []string{"c02-console", "c03-filter-order-limit", "c06-self-join", "c29-utf8"} {
		data, err := os.ReadFile("testdata/corpus/" + name + ".json")
		if err != nil {
			f.Fatal(err)
		}

		var c corpusCase
		if err := json.Unmarshal(data, &c); err != nil {
			f.Fatal(err)
		}

		sqls = append(sqls, c.SQL)
	}

	docs := make([]*Doc, 0, len(sqls))

	for _, s := range sqls {
		d, err := Index(s)
		if err != nil {
			f.Fatal(err)
		}

		docs = append(docs, d)
	}

	f.Fuzz(func(t *testing.T, which int, step string) {
		d := docs[uint(which)%uint(len(docs))]
		p := mkPlan([]string{"READ: $1:word, $2:corpus, $3:word_count | FROM bigquery-public-data.samples.shakespeare", step}, []string{step})

		m, err := d.MapPlan(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}

		for _, s := range p.Stages {
			checkBoxes(t, d.SQL, m.Stage(s.ID).Boxes)
		}
	})
}

// checkBoxes asserts what every map promises: boxes inside the text, on
// rune boundaries, sorted, none inside another.
func checkBoxes(t *testing.T, sql string, boxes []Box) {
	t.Helper()

	for i, b := range boxes {
		if b.Start < 0 || b.End > int32(len(sql)) || b.Start >= b.End {
			t.Fatalf("box %d out of the text: %+v", i, b)
		}

		if !utf8.RuneStart(sql[b.Start]) || (int(b.End) < len(sql) && !utf8.RuneStart(sql[b.End])) {
			t.Fatalf("box %d off a rune boundary", i)
		}

		if i > 0 && (boxes[i-1].Start > b.Start || boxes[i-1].End >= b.End) {
			t.Fatalf("boxes %d and %d out of order or nested: %+v %+v", i-1, i, boxes[i-1], b)
		}
	}
}
