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

	strong := tr.Complete && len(tr.Cols) > 0 && tr.Agg == nil

	if c.other != nil {
		tl := m.t.expr(stage, plan.NoVar, c.other)
		if !strong || !tl.Complete || tl.Agg != nil || tl.Foreign {
			return -1, false, false
		}

		tr.Cols = sortUnique(append(slices.Clone(tr.Cols), tl.Cols...))
		tr.Tables = sortUnique(append(slices.Clone(tr.Tables), tl.Tables...))
	}

	if !strong && !slices.ContainsFunc(c.lits, func(l string) bool { return !trivial[l] }) {
		return -1, false, false
	}

	found := -1

	for k, p := range m.d.Preds {
		if p.Op != c.op || !slices.Equal(p.Lits, c.lits) || (strong && (!sameSet(p.Cols, tr.Cols) || !m.fitsTables(p.Span, p.Block, tr.Tables))) {
			continue
		}

		if found >= 0 {
			return -1, false, false
		}

		found = k
	}

	return found, !strong, found >= 0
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
// is_null(x), not(is_null(x)), between(x, lo, hi) and in(x, v...).
func readCond(x *Expr) (cond, bool) {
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
			if j.Type == JoinCross || (j.Type == JoinComma && len(j.Pairs) == 0) {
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
		if j.Type == fam && hasPairs(j, pairs) {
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

// pairs traces the ON equalities to column names; a side that does not
// trace is "". nil when no side traces.
func (m *matcher) pairs(stage int64, conds []Cond) [][2]string {
	var out [][2]string

	traced := false

	for _, c := range conds {
		if c.R == nil {
			continue
		}

		var p [2]string

		for k, x := range []*Expr{c.L, c.R} {
			if tr := m.t.expr(stage, plan.NoVar, x); tr.Complete && tr.Agg == nil && !tr.Foreign && len(tr.Cols) == 1 {
				p[k] = tr.Cols[0]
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

// hasPairs reports whether every plan pair is one of the join's pairs,
// either way round; an untraced side matches anything.
func hasPairs(j Join, pairs [][2]string) bool {
	for _, p := range pairs {
		if !slices.ContainsFunc(j.Pairs, func(q [2]string) bool { return pairFits(p, q) }) {
			return false
		}
	}

	return true
}

func pairFits(p, q [2]string) bool {
	fit := func(a, b string) bool { return a == "" || a == b }

	return (fit(p[0], q[0]) && fit(p[1], q[1])) || (fit(p[0], q[1]) && fit(p[1], q[0]))
}

// window maps an ANALYTIC_FUNCTION step: calls with the same name and
// window shape, and the same PARTITION BY columns when those trace.
func (st *stageMatch) window(i int) {
	for _, d := range stepDefs(st.sv, i) {
		x := ParseExpr(d.Expr)
		if d.Kind != plan.DefExpr || x.Kind != XCall || x.Over == nil {
			continue
		}

		parts, traced := st.m.traceAll(st.sv.Stage, x.Over.Part)
		if !traced && st.foreign {
			continue
		}

		cands := st.m.windowCands(x, parts, traced)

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

// windowCands are the analytic calls with x's name and window shape, and
// its PARTITION BY columns when they trace.
func (m *matcher) windowCands(x *Expr, parts [][]string, traced bool) []int {
	dirs := orderDirs(x.Over.Order)

	var cands []int

	for k, c := range m.d.Calls {
		w := c.Window
		if w == nil || c.Name != x.Name || w.PartN != len(x.Over.Part) || !slices.Equal(w.OrderDir, dirs) {
			continue
		}

		if traced && !slices.EqualFunc(w.PartArgs, parts, sameSet) {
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
// columns.
func (m *matcher) traceAll(stage int64, xs []*Expr) ([][]string, bool) {
	out := make([][]string, 0, len(xs))

	for _, x := range xs {
		tr := m.t.expr(stage, plan.NoVar, x)
		if !tr.Complete || len(tr.Cols) == 0 || tr.Agg != nil || tr.Foreign {
			return nil, false
		}

		out = append(out, tr.Cols)
	}

	return out, len(xs) > 0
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
		if lim, ok := ParseLimit(sub); ok {
			if !st.foreign {
				st.limit(i, lim) // "$2 DESC | LIMIT 10": the LIMIT is its own substep
			}

			continue
		}

		items, lim, ok := ParseSort(sub)
		if !ok || st.foreign {
			continue
		}

		keys := make([]*Expr, 0, len(items))
		for _, it := range items {
			keys = append(keys, it.X)
		}

		cols, traced := st.m.traceAll(st.sv.Stage, slices.DeleteFunc(keys, func(x *Expr) bool { return x == nil }))
		if traced && len(cols) != len(items) {
			traced = false
		}

		wins, ords := st.sortCands(i, orderDirs(items), cols, traced)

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
}

// sortCands are the windows and query-level ORDER BYs that sort in these
// directions.
// When the sort keys trace (cols, traced), their columns must be the
// ORDER BY items' or the window's PARTITION BY and ORDER BY columns.
func (st *stageMatch) sortCands(i int, dirs []bool, cols [][]string, traced bool) (wins, ords []Box) {
	for _, c := range st.m.d.Calls {
		w := c.Window
		if w == nil || !slices.Equal(append(make([]bool, w.PartN), w.OrderDir...), dirs) {
			continue
		}

		if traced && !slices.EqualFunc(slices.Concat(w.PartArgs, w.OrderArgs), cols, sameSet) {
			continue
		}

		wins = append(wins, box(c.Span, KWindow, i, !traced))
	}

	for _, o := range st.m.d.Orders {
		if !slices.Equal(o.Dir, dirs) || (traced && !slices.EqualFunc(o.Items, cols, sameSet)) {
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

// limit boxes the one query-level LIMIT with literal lim.
func (st *stageMatch) limit(i int, lim string) {
	found := -1

	for k, l := range st.m.d.Limits {
		if l.Lit != lim {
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
