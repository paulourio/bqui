package sqlmap

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/plan"
)

// matcher maps the stages of one plan over one Doc.
type matcher struct {
	d *Doc
	p *plan.Plan
	r *plan.Resolver
	t *tracer
	// known holds, per table source, the columns any READ of that table
	// lists anywhere in the plan.
	known map[int32][]string
	aggs  map[varKey]aggPick
	owns  map[int32][]int // owned's memo
	res   map[int]resolved
}

// aggPick is the SQL call an aggregate origin maps to; call < 0 when
// none does.
type aggPick struct {
	calls []int // the calls boxed; several only when identical
	weak  bool
	cands []int // a strong match's candidates when they were several
}

func newMatcher(d *Doc, p *plan.Plan) *matcher {
	r := plan.NewResolver(p)
	m := &matcher{d: d, p: p, r: r, t: newTracer(r), known: make(map[int32][]string), aggs: make(map[varKey]aggPick), owns: make(map[int32][]int), res: make(map[int]resolved)}

	for _, s := range p.Stages {
		sv, ok := r.Stage(s.ID)
		if !ok {
			continue
		}

		for _, rd := range sv.Reads {
			if !rd.Table {
				continue
			}

			cols := readCols(sv, rd.Step)
			for _, src := range m.tableCands(rd.Source) {
				m.known[src] = sortUnique(append(m.known[src], cols...))
			}
		}
	}

	return m
}

// sane reports whether the SQL can be this plan's statement: when the
// plan reads tables, at least one of them is in the SQL.
func (m *matcher) sane() bool {
	reads := false

	for _, s := range m.p.Stages {
		sv, ok := m.r.Stage(s.ID)
		if !ok {
			continue
		}

		for _, rd := range sv.Reads {
			if !rd.Table {
				continue
			}

			reads = true

			if len(m.tableCands(rd.Source)) > 0 {
				return true
			}
		}
	}

	return !reads
}

// readCols are the column names a READ step lists.
func readCols(sv *plan.StageVars, step int) []string {
	var cols []string

	for _, d := range sv.Defs {
		if d.Step == step && d.Kind == plan.DefColumn && d.Column != "" {
			cols = append(cols, strings.ToLower(d.Column))
		}
	}

	return sortUnique(cols)
}

// stepDefs are the definitions a step makes, in variable order.
func stepDefs(sv *plan.StageVars, step int) []plan.Def {
	var out []plan.Def

	for _, d := range sv.Defs {
		if d.Step == step {
			out = append(out, d)
		}
	}

	slices.SortFunc(out, func(a, b plan.Def) int {
		if a.Substep != b.Substep {
			return a.Substep - b.Substep
		}

		return a.Var - b.Var
	})

	return out
}

// option is one way to read an ambiguous step: the SQL block it puts the
// step in and the boxes it draws there.
type option struct {
	block int32
	boxes []Box
}

// stageMatch collects one stage's boxes.
type stageMatch struct {
	m     *matcher
	s     plan.Stage
	sv    *plan.StageVars
	boxes []Box
	// fixed are the blocks a step of this stage matched with certainty.
	fixed map[int32]bool
	// aggBlocks are, per step, the blocks of its matched aggregates.
	aggBlocks map[int]map[int32]bool
	// pending are steps with several options, settled by affinity.
	pending  [][]option
	analytic bool
	// shapes counts the stage's analytic calls by windowShape.
	shapes map[string]int
	// reads are the stage's table READs, assigned to sources together.
	reads []tableRead
}

// stage maps one stage.
func (m *matcher) stage(s plan.Stage) []Box {
	sv, ok := m.r.Stage(s.ID)
	if !ok {
		return nil
	}

	st := &stageMatch{m: m, s: s, sv: sv, fixed: make(map[int32]bool), aggBlocks: make(map[int]map[int32]bool)}

	st.shapes = map[string]int{}

	for i, step := range s.Steps {
		if step.Kind != "ANALYTIC_FUNCTION" {
			continue
		}

		st.analytic = true

		for _, d := range stepDefs(sv, i) {
			if x := ParseExpr(d.Expr); x.Kind == XCall && x.Over != nil {
				st.shapes[windowShape(x)]++
			}
		}
	}

	// Aggregates first: GROUP BY affinity needs them.
	for n, pass := range [][]string{{"READ", "JOIN"}, {"AGGREGATE"}, {"FILTER", "ANALYTIC_FUNCTION", "SORT", "LIMIT", "COMPUTE", "WRITE"}} {
		for i, step := range s.Steps {
			if slices.Contains(pass, step.Kind) {
				st.step(i, step)
			}
		}

		if n == 0 {
			st.assignReads()
		}
	}

	st.settle()

	return st.boxes
}

func (st *stageMatch) step(i int, step plan.Step) {
	switch step.Kind {
	case "READ":
		st.read(i, step)
	case "JOIN":
		st.join(i, step)
	case "AGGREGATE":
		st.aggregate(i)
	case "FILTER":
		for _, sub := range step.Substeps {
			st.filter(i, ParseExpr(sub))
		}
	case "ANALYTIC_FUNCTION":
		st.window(i)
	case "SORT":
		st.sort(i, step)
	case "LIMIT":
		st.limitStep(i, step)
	case "COMPUTE":
		st.compute(i)
	case "WRITE":
		st.write(i)
	}
}

// add keeps a box drawn with certainty and remembers its block.
func (st *stageMatch) add(block int32, b ...Box) {
	st.boxes = append(st.boxes, b...)

	if block >= 0 {
		st.fixed[block] = true
	}
}

// choose keeps the only option, or leaves several for settle.
func (st *stageMatch) choose(opts []option) {
	switch len(opts) {
	case 0:
	case 1:
		st.add(opts[0].block, opts[0].boxes...)
	default:
		st.pending = append(st.pending, opts)
	}
}

// settle resolves the steps that had several options: an option in a
// block another step matched wins when it is the only one; otherwise a
// block shared by every unresolved step, when there is exactly one.
func (st *stageMatch) settle() {
	for st.settleFixed() {
	}

	if len(st.pending) < 2 {
		return
	}

	if b, ok := st.sharedBlock(); ok {
		for _, opts := range st.pending {
			st.take(opts, b)
		}
	}
}

// settleFixed resolves each pending step that has exactly one option in
// a fixed block; it reports whether it resolved any.
func (st *stageMatch) settleFixed() bool {
	changed := false

	st.pending = slices.DeleteFunc(st.pending, func(opts []option) bool {
		var in []option

		for _, o := range opts {
			if st.fixed[o.block] {
				in = append(in, o)
			}
		}

		if len(in) != 1 {
			return false
		}

		st.add(in[0].block, in[0].boxes...)
		changed = true

		return true
	})

	return changed
}

// sharedBlock is the one block every pending step has an option in.
func (st *stageMatch) sharedBlock() (int32, bool) {
	shared := map[int32]int{}

	for _, opts := range st.pending {
		seen := map[int32]bool{}

		for _, o := range opts {
			if !seen[o.block] {
				seen[o.block] = true
				shared[o.block]++
			}
		}
	}

	found, n := int32(-1), 0

	for b, k := range shared {
		if k == len(st.pending) {
			found, n = b, n+1
		}
	}

	return found, n == 1
}

// take keeps the option in block b, when it is the only one there.
func (st *stageMatch) take(opts []option, b int32) {
	var in []option

	for _, o := range opts {
		if o.block == b {
			in = append(in, o)
		}
	}

	if len(in) == 1 {
		st.add(in[0].block, in[0].boxes...)
	}
}

func box(s Span, k Kind, step int, weak bool) Box {
	return Box{Start: s.Start, End: s.End, Kind: k, Step: int16(step), Weak: weak} //nolint:gosec // steps are capped at plan.MaxSteps
}

// sameSet compares two sorted, unique name lists.
func sameSet(a, b []string) bool { return slices.Equal(a, b) }
