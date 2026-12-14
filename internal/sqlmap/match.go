package sqlmap

import (
	"context"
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
	// readPaths caches the literal-or-copy decision for each plan table name.
	readPaths map[string]readTablePath
	// known holds, per table source, the columns any READ of that table
	// lists anywhere in the plan.
	known map[int32]columnSet
	aggs  map[varKey]aggPick
	owns  map[int32][]int // owned's memo
	res   map[int]resolved
	// foreign memoizes foreignStage.
	foreign map[int64]bool
	// readSrc maps a uniquely assigned (stage, readStep) to its SQL Source.
	readSrc map[readRef]int32
	// omitted memoizes stageHasOmitted.
	omitted map[int64]bool
	// knowing marks the UNNEST sources whose knownCols is in progress.
	knowing map[int32]bool
	// fixedAt is the stages' stageMatch.fixedAt buffer, reused: stages
	// are matched one at a time.
	fixedAt []Span
}

// foreignStage reports a stage whose data comes only from tables the SQL
// does not name: its own READ tables and those of the stages it reads
// all match nothing (a view's body). Such a stage draws no box found by
// name and shape alone.
func (m *matcher) foreignStage(id int64) bool {
	named, unnamed := m.stageTables(id, map[int64]bool{})

	return unnamed > 0 && named == 0
}

// stageTables counts the READ tables of a stage and of the stages it
// reads, named in the SQL or not.
func (m *matcher) stageTables(id int64, seen map[int64]bool) (named, unnamed int) {
	if seen[id] {
		return 0, 0
	}

	seen[id] = true

	sv, ok := m.r.Stage(id)
	if !ok {
		return 0, 0
	}

	for _, rd := range sv.Reads {
		switch {
		case rd.Table && len(m.tableCands(rd.Source)) > 0:
			named++
		case rd.Table:
			unnamed++
		}
	}

	if s, ok := m.p.Stage(id); ok {
		for _, in := range s.Inputs {
			n, u := m.stageTables(in, seen)
			named, unnamed = named+n, unnamed+u
		}
	}

	return named, unnamed
}

// fitsTables reports whether the table sources the references inside a
// span of a block resolve to are tables a trace reads: a SUM(x) over
// another table with the same column names is not this one. A trace
// without tables, and references to CTEs or subqueries, fit.
func (m *matcher) fitsTables(s Span, block int32, tables []string) bool {
	if len(tables) == 0 {
		return true
	}

	for i, r := range m.d.Refs {
		if r.Block != block || r.Span.Start < s.Start || r.Span.End > s.End {
			continue
		}

		src := m.resolve(i).src
		if src < 0 && r.Alias && r.Src < 0 {
			src = m.unqualifiedOwner(i, true)
		}

		if src < 0 || m.d.Sources[src].Kind != SrcTable {
			continue
		}

		path := m.d.Sources[src].Path
		if !slices.ContainsFunc(tables, func(t string) bool { return m.readPath(t).matches(path) }) {
			return false
		}
	}

	return true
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
	m := &matcher{
		readPaths: make(map[string]readTablePath),

		d: d, p: p, r: r, known: make(map[int32]columnSet), aggs: make(map[varKey]aggPick),
		owns: make(map[int32][]int), res: make(map[int]resolved), foreign: make(map[int64]bool),
		readSrc: make(map[readRef]int32), omitted: make(map[int64]bool),
		knowing: make(map[int32]bool),
	}
	m.t = newTracer(r, func(source string) bool { return !plan.IsTable(source) || len(m.tableCands(source)) > 0 })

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
				known := m.known[src]
				known.names = sortUnique(append(known.names, cols.names...))
				known.partial = known.partial || cols.partial
				m.known[src] = known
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

// BigQuery displays at most the first sixteen columns of a READ.
const maxDisplayedReadColumns = 16

type columnSet struct {
	names   []string // nil when unknown
	partial bool     // a missing name cannot exclude this source
}

// readCols are the column names a READ step lists.
func readCols(sv *plan.StageVars, step int) columnSet {
	cols := columnSet{partial: sv.Cut.Defs > 0}
	count := 0

	for _, d := range sv.Defs {
		if d.Step != step || d.Kind != plan.DefColumn {
			continue
		}

		count++
		if d.Column == "" {
			cols.partial = true
		} else {
			cols.names = append(cols.names, strings.ToLower(d.Column))
		}
	}

	cols.names = sortUnique(cols.names)
	cols.partial = cols.partial || count >= maxDisplayedReadColumns

	return cols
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
	// fixedAt are the spans of the boxes drawn in those blocks; a pipe
	// query is one block across its set operation's branches, so the
	// branch a stage reads shows in these spans, not in the block's.
	fixedAt []Span
	// aggBlocks are, per step, the blocks of its matched aggregates.
	aggBlocks map[int]map[int32]bool
	// pending are steps with several options, settled by affinity.
	pending  [][]option
	analytic bool
	// shapes counts the stage's analytic calls by windowShape.
	shapes map[string]int
	// reads are the stage's table READs, assigned to sources together.
	reads []tableRead
	// foreign: the stage reads only tables the SQL does not name.
	foreign bool
}

// stage maps one stage.
func (m *matcher) stage(ctx context.Context, s plan.Stage) ([]Box, error) {
	sv, ok := m.r.Stage(s.ID)
	if !ok {
		return nil, nil
	}

	st := &stageMatch{m: m, s: s, sv: sv, fixed: make(map[int32]bool), fixedAt: m.fixedAt[:0], aggBlocks: make(map[int]map[int32]bool)}
	st.foreign = m.foreignStage(s.ID)

	st.countShapes()

	// READs first so assignReads resolves table instances before JOINs;
	// aggregates next because GROUP BY affinity needs them.
	for n, pass := range [][]string{{"READ"}, {"JOIN", "AGGREGATE"}, {"FILTER", "ANALYTIC_FUNCTION", "SORT", "LIMIT", "COMPUTE", "WRITE"}} {
		if err := st.pass(ctx, pass); err != nil {
			return nil, err
		}

		if n == 0 {
			st.assignReads()
		}
	}

	st.settle()

	m.fixedAt = st.fixedAt[:0]

	return st.boxes, nil
}

// countShapes counts the stage's analytic calls by windowShape.
func (st *stageMatch) countShapes() {
	st.shapes = map[string]int{}

	for i, step := range st.s.Steps {
		if step.Kind != "ANALYTIC_FUNCTION" {
			continue
		}

		st.analytic = true

		for _, d := range stepDefs(st.sv, i) {
			if x := ParseExpr(d.Expr); x.Kind == XCall && x.Over != nil {
				st.shapes[windowShape(x)]++
			}
		}
	}
}

// pass maps the stage's steps of the given kinds. One stage can hold
// thousands of substeps, so the time bound is checked before each step.
func (st *stageMatch) pass(ctx context.Context, kinds []string) error {
	for i, step := range st.s.Steps {
		if !slices.Contains(kinds, step.Kind) {
			continue
		}

		if err := ctx.Err(); err != nil {
			return err
		}

		st.step(i, step)
	}

	return nil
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

		for _, x := range b {
			st.fixedAt = append(st.fixedAt, Span{x.Start, x.End})
		}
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

// stageHasOmitted reports whether stage id or any stage it reads has
// a folded READ ("(N similar tables omitted)").
func (m *matcher) stageHasOmitted(id int64) bool {
	if v, ok := m.omitted[id]; ok {
		return v
	}

	v := m.findOmitted(id, map[int64]bool{})
	m.omitted[id] = v

	return v
}

func (m *matcher) findOmitted(id int64, seen map[int64]bool) bool {
	if seen[id] {
		return false
	}

	seen[id] = true

	if s, ok := m.p.Stage(id); ok {
		for _, step := range s.Steps {
			if step.Kind == "READ" && omitted(step) > 0 {
				return true
			}
		}

		for _, in := range s.Inputs {
			if m.findOmitted(in, seen) {
				return true
			}
		}
	}

	return false
}
