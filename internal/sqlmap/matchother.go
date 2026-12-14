package sqlmap

import (
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/plan"
)

// filterOps maps the plan's comparison names to Op.
var filterOps = map[string]Op{
	"EQUAL": OpEq, "NOT_EQUAL": OpNe, "LESS": OpLt, "LESS_OR_EQUAL": OpLe,
	"GREATER": OpGt, "GREATER_OR_EQUAL": OpGe, "LIKE": OpLike,
}

// trivial literals are the values BigQuery's own rewrites test (grouping
// flags, null checks): a filter on one never matches by shape alone.
var trivial = map[string]bool{"0": true, "1": true, "NULL": true, "TRUE": true, "FALSE": true, "": true}

// filter maps one FILTER condition, conjunct by conjunct.
func (st *stageMatch) filter(i int, x *Expr) {
	if x.Kind == XCall && x.Name == "AND" {
		for _, a := range x.Args {
			st.filter(i, a)
		}

		return
	}

	if p, weak, ok := st.m.pred(st.sv.Stage, x); ok && (!weak || !st.foreign) {
		pr := st.m.d.Preds[p]
		st.add(pr.Block, box(pr.Span, KFilter, i, weak))
	}
}

// pred finds the SQL conjunct a plan condition stands for: by operator,
// literals and traced columns, or, when the column side does not trace,
// by operator and a literal BigQuery's rewrites do not use.
func (m *matcher) pred(stage int64, x *Expr) (int, bool, bool) {
	c, ok := readCond(x)
	if !ok {
		return -1, false, false
	}

	tr := m.t.expr(stage, plan.NoVar, c.col)
	if tr.Foreign {
		return -1, false, false
	}

	if tr.Window != nil {
		return m.windowPred(stage, c, tr.Window)
	}

	if c.op == OpBool && !tr.Complete && tr.Undef {
		return m.unnestBoolPred(stage)
	}

	strong := tr.Complete && len(tr.Cols) > 0 && tr.Agg == nil
	folded := false

	if c.other != nil {
		var ok bool

		strong, folded, ok = m.predOther(stage, strong, &tr, c.other)
		if !ok {
			return -1, false, false
		}
	}

	if !strong && !slices.ContainsFunc(c.lits, func(l string) bool { return !trivial[l] }) {
		return -1, false, false
	}

	found := -1

	for k, p := range m.d.Preds {
		if !m.predMatches(p, c, tr, strong, folded) {
			continue
		}

		if found >= 0 {
			return -1, false, false
		}

		found = k
	}

	return found, !strong, found >= 0
}

func (m *matcher) predMatches(p Pred, c cond, tr Trace, strong, folded bool) bool {
	if p.Op != c.op || !slices.Equal(p.Lits, c.lits) {
		return false
	}

	if folded {
		return p.TwoCols &&
			m.spanDistinctSources(p.Block, p.Span) >= 2 &&
			containsAll(m.predCols(p), tr.Cols) &&
			m.fitsTables(p.Span, p.Block, tr.Tables)
	}

	return !strong || (sameSet(m.predCols(p), tr.Cols) && m.fitsTables(p.Span, p.Block, tr.Tables))
}

func (m *matcher) predOther(stage int64, strong bool, tr *Trace, other *Expr) (nextStrong, folded, ok bool) {
	tl := m.t.expr(stage, plan.NoVar, other)
	if tl.Agg != nil || tl.Foreign {
		return false, false, false
	}

	switch {
	case strong && tl.Complete:
	case m.stageHasOmitted(stage) && ((strong && tl.Undef) || (tl.Complete && len(tl.Cols) > 0 && tr.Undef)):
		strong = true
		folded = true
	default:
		return false, false, false
	}

	tr.Cols = sortUnique(append(slices.Clone(tr.Cols), tl.Cols...))
	tr.Tables = sortUnique(append(slices.Clone(tr.Tables), tl.Tables...))

	return strong, folded, true
}

func (m *matcher) spanDistinctSources(block int32, s Span) int {
	var seen []int32

	for i, r := range m.d.Refs {
		if r.Block != block || r.Span.Start < s.Start || r.Span.End > s.End {
			continue
		}

		if src := m.resolve(i).src; src >= 0 && !slices.Contains(seen, src) {
			seen = append(seen, src)
		}
	}

	return len(seen)
}

// predCols returns the column paths referenced directly inside p, with
// UNNEST aliases expanded via resolve.
func (m *matcher) predCols(p Pred) []string {
	var cols []string

	for i, r := range m.d.Refs {
		if r.Block == p.Block && r.Span.Start >= p.Span.Start && r.Span.End <= p.Span.End {
			cols = append(cols, m.resolve(i).path)
		}
	}

	if len(cols) == 0 {
		return p.Cols
	}

	if slices.Contains(p.Cols, "*") {
		cols = append(cols, "*")
	}

	return sortUnique(cols)
}

// unnestBoolPred maps a bare boolean variable FILTER "$n" whose variable
// is undefined in stage (an UNNEST-flattened column such as
// hits.isEntrance) to the unique OpBool predicate whose UNNEST-resolved
// path matches a READ column of stage.
func (m *matcher) unnestBoolPred(stage int64) (int, bool, bool) {
	sv, ok := m.r.Stage(stage)
	if !ok {
		return -1, false, false
	}

	found := -1

	for k, p := range m.d.Preds {
		if !isUnnestBoolPredOp(p) || !m.predBlockFitsStage(stage, p.Block) {
			continue
		}

		cols := m.predCols(p)
		if len(cols) != 1 || !m.predThroughUnnest(p) || !m.stageReadsCol(sv, p, cols[0]) {
			continue
		}

		if found >= 0 {
			return -1, false, false
		}

		found = k
	}

	return found, true, found >= 0
}

func isUnnestBoolPredOp(p Pred) bool {
	if p.Op == OpBool {
		return true
	}

	return (p.Op == OpEq || p.Op == OpNe) && len(p.Lits) == 1 && (p.Lits[0] == "TRUE" || p.Lits[0] == "FALSE")
}

func (m *matcher) predThroughUnnest(p Pred) bool {
	for i, r := range m.d.Refs {
		if r.Block != p.Block || r.Span.Start < p.Span.Start || r.Span.End > p.Span.End {
			continue
		}

		src := r.Src
		if src < 0 {
			src = m.unqualifiedOwner(i, false)
		}

		if src >= 0 && m.d.Sources[src].Kind == SrcUnnest && m.d.Sources[src].Elem >= 0 {
			return true
		}
	}

	return false
}

func (m *matcher) stageReadsCol(sv *plan.StageVars, p Pred, col string) bool {
	for _, d := range sv.Defs {
		if d.Kind != plan.DefColumn || !strings.EqualFold(d.Column, col) {
			continue
		}

		if m.t.named(d.Source) && m.fitsTables(p.Span, p.Block, []string{d.Source}) {
			return true
		}
	}

	return false
}

// windowPred matches a filter over an analytic function (such as QUALIFY
// ROW_NUMBER() OVER (...) = 1) against a Pred holding that analytic call.
func (m *matcher) windowPred(stage int64, c cond, w *WindowOrigin) (int, bool, bool) {
	if c.other != nil {
		return -1, false, false
	}

	traced := w.PartTraced || w.OrderTraced || (w.Arg.Complete && len(w.Arg.Cols) > 0)
	found := -1

	for k, p := range m.d.Preds {
		if p.Op != c.op || !slices.Equal(p.Lits, c.lits) || !m.predBlockFitsStage(stage, p.Block) || !m.predHasWindow(p, w) {
			continue
		}

		if found >= 0 {
			return -1, false, false
		}

		found = k
	}

	return found, !traced, found >= 0
}

func (m *matcher) predHasWindow(p Pred, w *WindowOrigin) bool {
	if m.spanHasWindow(p.Block, p.Span, w) {
		return true
	}

	if p.Block < 0 || int(p.Block) >= len(m.d.Blocks) {
		return false
	}

	for _, r := range m.d.Refs {
		if !r.Alias || r.Block != p.Block || r.Span.Start < p.Span.Start || r.Span.End > p.Span.End {
			continue
		}

		for _, it := range m.d.Blocks[p.Block].Items {
			if strings.EqualFold(it.Name, r.Col) && m.spanHasWindow(p.Block, it.Span, w) {
				return true
			}
		}
	}

	return false
}

func (m *matcher) spanHasWindow(block int32, span Span, w *WindowOrigin) bool {
	for _, c := range m.d.Calls {
		cw := c.Window
		if cw == nil || c.Block != block || c.Span.Start < span.Start || c.Span.End > span.End {
			continue
		}

		if c.Name != w.Name || cw.PartN != w.PartN || !slices.Equal(cw.OrderDir, w.OrderDir) {
			continue
		}

		if w.PartTraced && !slices.EqualFunc(cw.PartArgs, w.PartCols, sameSet) {
			continue
		}

		if w.OrderTraced && !slices.EqualFunc(cw.OrderArgs, w.OrderCols, sameSet) {
			continue
		}

		if w.Arg.Complete && len(w.Arg.Cols) > 0 && !sameSet(c.Args, w.Arg.Cols) {
			continue
		}

		if !m.fitsTables(c.Span, c.Block, w.Tables) {
			continue
		}

		return true
	}

	return false
}

// predBlockFitsStage reports whether block is compatible with the assigned
// table READ blocks of stage (and its input stages): either one of those
// blocks, an enclosing parent block, or a consumer block referencing one
// via a CTE or subquery (excluding disjoint UNION ALL branches).
func (m *matcher) predBlockFitsStage(stage int64, block int32) bool {
	if block < 0 {
		return true
	}

	assigned := map[int32]bool{}
	m.collectAssignedReadBlocks(stage, map[int64]bool{}, assigned)

	if len(assigned) == 0 {
		return true
	}

	return m.blockReachesAny(block, assigned, map[int32]bool{})
}

func (m *matcher) collectAssignedReadBlocks(id int64, seen map[int64]bool, out map[int32]bool) {
	if seen[id] {
		return
	}

	seen[id] = true

	if s, ok := m.p.Stage(id); ok {
		for step := range s.Steps {
			if src, found := m.readSrc[readRef{stage: id, step: step}]; found && src >= 0 {
				if b := m.d.Sources[src].Block; b >= 0 {
					out[b] = true
				}
			}
		}

		for _, in := range s.Inputs {
			m.collectAssignedReadBlocks(in, seen, out)
		}
	}
}

func (m *matcher) blockReachesAny(block int32, targets, seen map[int32]bool) bool {
	if block < 0 || int(block) >= len(m.d.Blocks) || seen[block] {
		return false
	}

	if targets[block] {
		return true
	}

	seen[block] = true

	// Check if block consumes a target block through a CTE or subquery source.
	for _, srcIdx := range m.d.Blocks[block].Sources {
		s := m.d.Sources[srcIdx]
		if (s.Kind == SrcCTE || s.Kind == SrcSubquery) && s.Def >= 0 {
			if m.blockReachesAny(s.Def, targets, seen) {
				return true
			}
		}
	}

	// Check if a target block sits inside block as a scalar/filter subquery.
	for tb := range targets {
		for cur := tb; cur >= 0 && int(cur) < len(m.d.Blocks); cur = m.d.Blocks[cur].Parent {
			if cur == block {
				return true
			}
		}
	}

	return false
}

// cond is a plan condition read as SQL would write it: an operator, the
// column side, and the other side (a non-literal) or the literals.
type cond struct {
	op    Op
	col   *Expr
	other *Expr
	lits  []string
}

// readCond reads a comparison (flipped when the literal comes first),
// is_null(x), not(is_null(x)), between(x, lo, hi), in(x, v...) and a
// bare boolean variable.
func readCond(x *Expr) (cond, bool) {
	if x.Kind == XVar {
		return cond{op: OpBool, col: x}, true
	}

	if x.Kind != XCall || len(x.Args) == 0 {
		return cond{}, false
	}

	switch {
	case x.Name == "IS_NULL" && len(x.Args) == 1:
		return cond{op: OpIsNull, col: x.Args[0]}, x.Args[0].Kind != XLit
	case x.Name == "NOT" && len(x.Args) == 1 && x.Args[0].Kind == XCall && x.Args[0].Name == "IS_NULL" && len(x.Args[0].Args) == 1:
		col := x.Args[0].Args[0]

		return cond{op: OpIsNotNull, col: col}, col.Kind != XLit
	case x.Name == "BETWEEN" && len(x.Args) == 3:
		return litsCond(OpBetween, x.Args)
	case x.Name == "IN" && len(x.Args) >= 2:
		return litsCond(OpIn, x.Args)
	}

	return compareCond(x)
}

// compareCond reads a two-sided comparison, flipped when the literal
// comes first.
func compareCond(x *Expr) (cond, bool) {
	op, ok := filterOps[x.Name]
	if !ok || len(x.Args) != 2 {
		return cond{}, false
	}

	col, other := x.Args[0], x.Args[1]
	if col.Kind == XLit {
		col, other = other, col

		if f, ok := flipped[op]; ok {
			op = f
		}
	}

	switch {
	case col.Kind == XLit:
		return cond{}, false
	case other.Kind == XLit:
		return cond{op: op, col: col, lits: []string{other.Lit}}, true
	}

	return cond{op: op, col: col, other: other}, true
}

// litsCond is x op (literals...): BETWEEN and IN.
func litsCond(op Op, args []*Expr) (cond, bool) {
	c := cond{op: op, col: args[0]}

	for _, a := range args[1:] {
		if a.Kind != XLit {
			return cond{}, false
		}

		c.lits = append(c.lits, a.Lit)
	}

	return c, c.col.Kind != XLit
}

// join maps a JOIN step: its family and ON equalities against the
// statement's joins.
func (st *stageMatch) join(i int, step plan.Step) {
	if st.foreign {
		return // a view's join, not the statement's
	}

	for _, sub := range step.Substeps {
		words, conds, ok := ParseJoin(sub)
		if !ok {
			continue
		}

		fam, ok := planFamily(words)
		if !ok {
			return
		}

		cands := st.joinCands(fam, conds)
		if len(cands) == 1 {
			j := st.m.d.Joins[cands[0]]
			st.add(j.Block, box(j.Span, KJoin, i, false))
		}

		return
	}
}

// joinCands are the SQL joins of a plan join's family whose equality
// pairs hold the traced ON columns; a cross join matches any cross or
// comma join.
func (st *stageMatch) joinCands(fam JoinFamily, conds []Cond) []int {
	var cands []int

	if fam == JoinCross {
		for k, j := range st.m.d.Joins {
			if (j.Type == JoinCross || (j.Type == JoinComma && len(j.Pairs) == 0)) && st.inBranch(j.Span) {
				cands = append(cands, k)
			}
		}

		return cands
	}

	pairs := st.m.pairs(st.sv.Stage, conds)
	if pairs == nil {
		return nil
	}

	for k, j := range st.m.d.Joins {
		if j.Type == fam && st.m.hasPairs(j, pairs) {
			cands = append(cands, k)
		}
	}

	return cands
}

// planFamily reads a JOIN's family from the words before JOIN; SEMI and
// ANTI joins (IN and EXISTS subqueries) are not mapped.
func planFamily(words []string) (JoinFamily, bool) {
	fam := JoinInner

	for _, w := range words {
		switch w {
		case "SEMI", "ANTI":
			return 0, false
		case "LEFT", "RIGHT", "FULL", "OUTER":
			fam = JoinOuter
		case "CROSS":
			fam = JoinCross
		}
	}

	return fam, true
}

type joinPair struct {
	cols [2]string
	srcs [2]int32
}

// pairs traces the ON equalities to column names and uniquely assigned
// SQL table sources; a side that does not trace is "". nil when no side
// traces.
func (m *matcher) pairs(stage int64, conds []Cond) []joinPair {
	var out []joinPair

	traced := false

	for _, c := range conds {
		if c.R == nil {
			continue
		}

		p := joinPair{srcs: [2]int32{-1, -1}}

		for k, x := range []*Expr{c.L, c.R} {
			if tr := m.t.expr(stage, plan.NoVar, x); tr.Complete && tr.Agg == nil && !tr.Foreign && len(tr.Cols) == 1 {
				p.cols[k] = tr.Cols[0]
				p.srcs[k] = m.tracedSrc(tr)
				traced = true
			}
		}

		out = append(out, p)
	}

	if !traced {
		return nil
	}

	return out
}

func (m *matcher) tracedSrc(tr Trace) int32 {
	if len(tr.Reads) != 1 {
		return -1
	}

	if src, ok := m.readSrc[tr.Reads[0]]; ok {
		return src
	}

	return -1
}

// hasPairs reports whether every plan pair is one of the join's pairs,
// either way round; an untraced side or unresolved source matches
// anything.
func (m *matcher) hasPairs(j Join, pairs []joinPair) bool {
	for _, p := range pairs {
		if !m.pairFitsJoinSides(j, p) {
			return false
		}

		matched := false

		for idx := range j.Pairs {
			if pairFits(p, m.joinPairAt(j, idx)) {
				matched = true

				break
			}
		}

		if !matched {
			return false
		}
	}

	return true
}

func (m *matcher) pairFitsJoinSides(j Join, p joinPair) bool {
	if j.RightEnd <= j.RightStart {
		return true
	}

	return (m.srcFitsRange(p.srcs[0], j.LeftStart, j.LeftEnd) && m.srcFitsRange(p.srcs[1], j.RightStart, j.RightEnd)) ||
		(m.srcFitsRange(p.srcs[0], j.RightStart, j.RightEnd) && m.srcFitsRange(p.srcs[1], j.LeftStart, j.LeftEnd))
}

func (m *matcher) srcFitsRange(src, start, end int32) bool {
	if src < 0 || (src >= start && src < end) {
		return true
	}

	for sIdx := max(int32(0), start); sIdx < end && int(sIdx) < len(m.d.Sources); sIdx++ {
		s := m.d.Sources[sIdx]
		if (s.Kind == SrcCTE || s.Kind == SrcSubquery) && s.Def >= 0 {
			if m.blockContainsSrc(s.Def, src, map[int32]bool{}) {
				return true
			}
		}
	}

	return false
}

func (m *matcher) blockContainsSrc(block, targetSrc int32, seen map[int32]bool) bool {
	if block < 0 || int(block) >= len(m.d.Blocks) || seen[block] {
		return false
	}

	seen[block] = true

	for _, sIdx := range m.d.Blocks[block].Sources {
		if sIdx == targetSrc {
			return true
		}

		s := m.d.Sources[sIdx]
		if (s.Kind == SrcCTE || s.Kind == SrcSubquery) && s.Def >= 0 && m.blockContainsSrc(s.Def, targetSrc, seen) {
			return true
		}
	}

	for bIdx := range m.d.Blocks {
		if m.d.Blocks[bIdx].Parent == block && m.blockContainsSrc(int32(bIdx), targetSrc, seen) {
			return true
		}
	}

	return false
}

func (m *matcher) joinPairAt(j Join, idx int) joinPair {
	q := joinPair{cols: j.Pairs[idx], srcs: [2]int32{-1, -1}}

	if idx >= len(j.PairRefs) {
		return q
	}

	for side := range 2 {
		if refIdx := j.PairRefs[idx][side]; refIdx >= 0 {
			if src := m.resolve(int(refIdx)).src; src >= 0 && m.d.Sources[src].Kind == SrcTable {
				q.srcs[side] = src
			}
		}
	}

	return q
}

func pairFits(p, q joinPair) bool {
	fitCol := func(a, b string) bool { return a == "" || a == b }
	fitSrc := func(a, b int32) bool { return a < 0 || b < 0 || a == b }

	return (fitCol(p.cols[0], q.cols[0]) && fitSrc(p.srcs[0], q.srcs[0]) &&
		fitCol(p.cols[1], q.cols[1]) && fitSrc(p.srcs[1], q.srcs[1])) ||
		(fitCol(p.cols[0], q.cols[1]) && fitSrc(p.srcs[0], q.srcs[1]) &&
			fitCol(p.cols[1], q.cols[0]) && fitSrc(p.srcs[1], q.srcs[0]))
}

// window maps an ANALYTIC_FUNCTION step: calls with the same name and
// window shape, and the same PARTITION BY, ORDER BY and argument columns
// when those trace.
func (st *stageMatch) window(i int) {
	for _, d := range stepDefs(st.sv, i) {
		x := ParseExpr(d.Expr)
		if d.Kind != plan.DefExpr || x.Kind != XCall || x.Over == nil {
			continue
		}

		tr := st.m.t.expr(st.sv.Stage, d.Var, x)
		if tr.Foreign || tr.Window == nil {
			continue
		}

		w := tr.Window
		traced := w.PartTraced || w.OrderTraced || (w.Arg.Complete && len(w.Arg.Cols) > 0)

		if !traced && st.foreign {
			continue
		}

		cands := st.m.windowCands(w)

		// The stage computes as many calls of this shape as the SQL
		// holds: it computes them all (two identical windows over
		// different columns that the plan does not trace).
		if len(cands) == 1 || (!traced && len(cands) == st.shapes[windowShape(x)]) {
			for _, k := range cands {
				c := st.m.d.Calls[k]
				st.add(c.Block, box(c.Span, KWindow, i, !traced))
			}
		}
	}
}

// windowCands are the analytic calls with w's name and window shape,
// traced columns, and compatible table sources.
func (m *matcher) windowCands(w *WindowOrigin) []int {
	var cands []int

	for k, c := range m.d.Calls {
		cw := c.Window
		if cw == nil || c.Name != w.Name || cw.PartN != w.PartN || !slices.Equal(cw.OrderDir, w.OrderDir) {
			continue
		}

		if w.PartTraced && !slices.EqualFunc(cw.PartArgs, w.PartCols, sameSet) {
			continue
		}

		if w.OrderTraced && !slices.EqualFunc(cw.OrderArgs, w.OrderCols, sameSet) {
			continue
		}

		if w.Arg.Complete && len(w.Arg.Cols) > 0 && !sameSet(c.Args, w.Arg.Cols) {
			continue
		}

		if !m.fitsTables(c.Span, c.Block, w.Tables) {
			continue
		}

		cands = append(cands, k)
	}

	return cands
}

// windowShape keys an analytic call by name, partition count and order
// directions.
func windowShape(x *Expr) string {
	var key strings.Builder

	key.WriteString(x.Name + "/" + strconv.Itoa(len(x.Over.Part)))

	for _, it := range x.Over.Order {
		key.WriteString("/" + strconv.FormatBool(it.Desc))
	}

	return key.String()
}

// traceAll traces each expression; traced is true when all are complete
// columns, and foreign is true if any traces to a foreign table.
func (m *matcher) traceAll(stage int64, xs []*Expr) (cols [][]string, tables []string, traced, foreign bool) {
	cols = make([][]string, 0, len(xs))
	traced = len(xs) > 0

	for _, x := range xs {
		tr := m.t.expr(stage, plan.NoVar, x)
		if tr.Foreign {
			foreign = true
		}

		tables = append(tables, tr.Tables...)

		if !tr.Complete || len(tr.Cols) == 0 || tr.Agg != nil || tr.Foreign {
			traced = false

			continue
		}

		cols = append(cols, tr.Cols)
	}

	if !traced {
		cols = nil
	}

	return cols, sortUnique(tables), traced, foreign
}

func orderDirs(items []OrderItem) []bool {
	out := make([]bool, 0, len(items))
	for _, it := range items {
		out = append(out, it.Desc)
	}

	return out
}

// sort maps a SORT step by its directions: a window whose PARTITION BY
// (ascending) and ORDER BY give them, or a query-level ORDER BY. Windows
// come first in a stage that computes an analytic function.
func (st *stageMatch) sort(i int, step plan.Step) {
	for _, sub := range step.Substeps {
		st.sortSubstep(i, sub)
	}
}

func (st *stageMatch) sortSubstep(i int, sub string) {
	if lim, ok := ParseLimit(sub); ok {
		if !st.foreign {
			st.limit(i, lim) // "$2 DESC | LIMIT 10": the LIMIT is its own substep
		}

		return
	}

	items, lim, ok := ParseSort(sub)
	if !ok || st.foreign {
		return
	}

	keys := make([]*Expr, 0, len(items))
	for _, it := range items {
		keys = append(keys, it.X)
	}

	cols, tables, traced, foreign := st.m.traceAll(st.sv.Stage, slices.DeleteFunc(keys, func(x *Expr) bool { return x == nil }))
	if foreign {
		return
	}

	if traced && len(cols) != len(items) {
		traced = false
	}

	wins, ords := st.sortCands(i, orderDirs(items), cols, tables, traced)

	switch {
	case st.analytic && len(wins) == 1:
		st.add(-1, wins[0])
	case len(wins)+len(ords) == 1:
		st.add(-1, slices.Concat(wins, ords)...)
	}

	if lim != "" {
		st.limit(i, lim)
	}
}

// sortCands are the windows and query-level ORDER BYs that sort in these
// directions.
// When the sort keys trace (cols, traced), their columns must be the
// ORDER BY items' or the window's PARTITION BY and ORDER BY columns.
func (st *stageMatch) sortCands(i int, dirs []bool, cols [][]string, tables []string, traced bool) (wins, ords []Box) {
	for _, c := range st.m.d.Calls {
		w := c.Window
		if w == nil || !slices.Equal(append(make([]bool, w.PartN), w.OrderDir...), dirs) {
			continue
		}

		if traced && !slices.EqualFunc(slices.Concat(w.PartArgs, w.OrderArgs), cols, sameSet) {
			continue
		}

		if !st.m.fitsTables(c.Span, c.Block, tables) {
			continue
		}

		wins = append(wins, box(c.Span, KWindow, i, !traced))
	}

	for _, o := range st.m.d.Orders {
		if !slices.Equal(o.Dir, dirs) || (traced && !slices.EqualFunc(o.Items, cols, sameSet)) {
			continue
		}

		if !st.m.fitsTables(o.Span, o.Block, tables) {
			continue
		}

		ords = append(ords, box(o.Span, KSort, i, !traced))
	}

	return wins, ords
}

// limitStep maps a LIMIT step.
func (st *stageMatch) limitStep(i int, step plan.Step) {
	if st.foreign {
		return
	}

	for _, sub := range step.Substeps {
		if lim, ok := ParseLimit(sub); ok {
			st.limit(i, lim)
		}
	}
}

// inBranch reports whether text at s can belong to this stage: not in
// another operand of a set operation than every box the stage drew in a
// matched block. A stage with no matched block may reach anything.
func (st *stageMatch) inBranch(s Span) bool {
	if len(st.fixed) == 0 {
		return true
	}

	for _, at := range st.fixedAt {
		if !st.m.d.apart(at, s) {
			return true
		}
	}

	if len(st.fixedAt) > 0 {
		return false
	}

	for b := range st.fixed { // blocks matched without a box
		if !st.m.d.apart(st.m.d.Blocks[b].Span, s) {
			return true
		}
	}

	return false
}

// limit boxes the one query-level LIMIT with literal lim.
func (st *stageMatch) limit(i int, lim string) {
	found := -1

	for k, l := range st.m.d.Limits {
		if l.Lit != lim || !st.inBranch(l.Span) {
			continue
		}

		if found >= 0 {
			return
		}

		found = k
	}

	if found >= 0 {
		st.add(-1, box(st.m.d.Limits[found].Span, KLimit, i, true))
	}
}

// write boxes the statement's target when a WRITE goes to it.
func (st *stageMatch) write(i int) {
	t := st.m.d.Target
	if t.Path == nil {
		return
	}

	for name := range st.sv.Writes {
		if plan.IsTable(name) && pathSuffix(t.Path, strings.Split(strings.ReplaceAll(name, "`", ""), ".")) {
			st.add(-1, box(t.Span, KTarget, i, false))

			return
		}
	}
}
