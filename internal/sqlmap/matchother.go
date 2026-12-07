package sqlmap

import (
	"slices"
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

	if p, weak, ok := st.m.pred(st.sv.Stage, x); ok {
		pr := st.m.d.Preds[p]
		st.add(pr.Block, box(pr.Span, KFilter, i, weak))
	}
}

// pred finds the SQL conjunct a plan comparison stands for: by operator,
// literal and traced columns, or, when the column side does not trace,
// by operator and a literal BigQuery's rewrites do not use.
func (m *matcher) pred(stage int64, x *Expr) (int, bool, bool) {
	op, col, lit, ok := orient(x)
	if !ok {
		return -1, false, false
	}

	var lits []string
	if lit.Kind == XLit {
		lits = []string{lit.Lit}
	}

	tr := m.t.expr(stage, plan.NoVar, col)
	strong := tr.Complete && len(tr.Cols) > 0 && tr.Agg == nil

	if lit.Kind != XLit {
		tl := m.t.expr(stage, plan.NoVar, lit)
		if !strong || !tl.Complete || tl.Agg != nil {
			return -1, false, false
		}

		tr.Cols = sortUnique(append(slices.Clone(tr.Cols), tl.Cols...))
	}

	if !strong && (lits == nil || trivial[lits[0]]) {
		return -1, false, false
	}

	found := -1

	for k, p := range m.d.Preds {
		if p.Op != op || !slices.Equal(p.Lits, lits) || (strong && !sameSet(p.Cols, tr.Cols)) {
			continue
		}

		if found >= 0 {
			return -1, false, false
		}

		found = k
	}

	return found, !strong, found >= 0
}

// orient reads a plan comparison as column side, operator and other
// side, flipping it when the literal comes first.
func orient(x *Expr) (Op, *Expr, *Expr, bool) {
	op, ok := filterOps[x.Name]
	if x.Kind != XCall || !ok || len(x.Args) != 2 {
		return OpOther, nil, nil, false
	}

	col, lit := x.Args[0], x.Args[1]
	if col.Kind == XLit {
		col, lit = lit, col

		if f, ok := flipped[op]; ok {
			op = f
		}
	}

	return op, col, lit, col.Kind != XLit
}

// join maps a JOIN step: its family and ON equalities against the
// statement's joins.
func (st *stageMatch) join(i int, step plan.Step) {
	for _, sub := range step.Substeps {
		words, conds, ok := ParseJoin(sub)
		if !ok {
			continue
		}

		fam, ok := planFamily(words)
		if !ok {
			return
		}

		pairs := st.m.pairs(st.sv.Stage, conds)
		if pairs == nil {
			return
		}

		var cands []int

		for k, j := range st.m.d.Joins {
			if j.Type == fam && hasPairs(j, pairs) {
				cands = append(cands, k)
			}
		}

		if len(cands) == 1 {
			j := st.m.d.Joins[cands[0]]
			st.add(j.Block, box(j.Span, KJoin, i, false))
		}

		return
	}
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
			if tr := m.t.expr(stage, plan.NoVar, x); tr.Complete && tr.Agg == nil && len(tr.Cols) == 1 {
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

		dirs := orderDirs(x.Over.Order)
		parts, traced := st.m.traceAll(st.sv.Stage, x.Over.Part)

		var cands []int

		for k, c := range st.m.d.Calls {
			w := c.Window
			if w == nil || c.Name != x.Name || w.PartN != len(x.Over.Part) || !slices.Equal(w.OrderDir, dirs) {
				continue
			}

			if traced && !slices.EqualFunc(w.PartArgs, parts, sameSet) {
				continue
			}

			cands = append(cands, k)
		}

		if len(cands) == 1 {
			c := st.m.d.Calls[cands[0]]
			st.add(c.Block, box(c.Span, KWindow, i, !traced))
		}
	}
}

// traceAll traces each expression; traced is true when all are complete
// columns.
func (m *matcher) traceAll(stage int64, xs []*Expr) ([][]string, bool) {
	out := make([][]string, 0, len(xs))

	for _, x := range xs {
		tr := m.t.expr(stage, plan.NoVar, x)
		if !tr.Complete || len(tr.Cols) == 0 || tr.Agg != nil {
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
		items, lim, ok := ParseSort(sub)
		if !ok {
			continue
		}

		dirs := orderDirs(items)

		var wins, ords []Box

		for _, c := range st.m.d.Calls {
			if w := c.Window; w != nil && slices.Equal(append(make([]bool, w.PartN), w.OrderDir...), dirs) {
				wins = append(wins, box(c.Span, KWindow, i, true))
			}
		}

		for _, o := range st.m.d.Orders {
			if slices.Equal(o.Dir, dirs) {
				ords = append(ords, box(o.Span, KSort, i, true))
			}
		}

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

// limitStep maps a LIMIT step.
func (st *stageMatch) limitStep(i int, step plan.Step) {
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
