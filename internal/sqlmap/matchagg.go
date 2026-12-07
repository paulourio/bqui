package sqlmap

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/plan"
)

// aggregate maps an AGGREGATE step: its aggregate calls, then its GROUP
// BY keys.
func (st *stageMatch) aggregate(i int) {
	var keys []Trace

	for _, d := range stepDefs(st.sv, i) {
		if d.Kind != plan.DefExpr && d.Kind != plan.DefUnpack {
			continue
		}

		if d.GroupKey {
			keys = append(keys, st.m.t.trace(st.sv.Stage, d.Var))

			continue
		}

		if x := ParseExpr(d.Expr); x.Kind != XCall {
			continue
		}

		tr := st.m.t.trace(st.sv.Stage, d.Var)
		if tr.Agg == nil || tr.Agg.PassThrough {
			continue
		}

		pick := st.m.aggCall(tr.Agg)
		if pick.call < 0 {
			continue
		}

		c := st.m.d.Calls[pick.call]
		st.add(c.Block, box(c.Span, KAggregate, i, pick.weak))

		if st.aggBlocks[i] == nil {
			st.aggBlocks[i] = map[int32]bool{}
		}

		st.aggBlocks[i][c.Block] = true
	}

	st.groupBy(i, keys)
}

// aggCall finds the SQL call an aggregate origin stands for, once per
// origin.
func (m *matcher) aggCall(o *AggOrigin) aggPick {
	k := varKey{o.Stage, o.Var}
	if p, ok := m.aggs[k]; ok {
		return p
	}

	p := m.findAgg(o)
	m.aggs[k] = p

	return p
}

func (m *matcher) findAgg(o *AggOrigin) aggPick {
	var cands []int

	for i, c := range m.d.Calls {
		if c.Agg && sqlName(c.Name) == o.Name && sameShape(c, o.Shape) {
			cands = append(cands, i)
		}
	}

	if o.Arg.Complete && len(o.Arg.Cols) > 0 && !o.OverAgg {
		cands = slices.DeleteFunc(cands, func(i int) bool { return !sameSet(m.d.Calls[i].Args, o.Arg.Cols) })

		if o.Name == "COUNT" {
			cands = m.countDistinct(cands, o.Arg.Distinct || o.Arg.Keyed)
		}

		if len(cands) == 1 {
			return aggPick{call: cands[0]}
		}

		return aggPick{call: -1}
	}

	if !weakAgg(o) || len(cands) != 1 {
		return aggPick{call: -1}
	}

	return aggPick{call: cands[0], weak: true}
}

// sqlName is the plan's name for a SQL aggregate: STRING_AGG runs as
// ARRAY_AGG with its separator as a literal argument.
func sqlName(name string) string {
	if name == "STRING_AGG" {
		return "ARRAY_AGG"
	}

	return name
}

// countDistinct keeps the COUNT calls whose DISTINCT matches the plan's
// (a GROUP BY key before the COUNT is the dedupe of COUNT(DISTINCT x)).
// A block holding both COUNT(x) and COUNT(DISTINCT x) keeps none.
func (m *matcher) countDistinct(cands []int, distinct bool) []int {
	for _, a := range cands {
		for _, b := range cands {
			ca, cb := m.d.Calls[a], m.d.Calls[b]
			if ca.Block == cb.Block && ca.Distinct != cb.Distinct {
				return nil
			}
		}
	}

	return slices.DeleteFunc(cands, func(i int) bool { return m.d.Calls[i].Distinct != distinct })
}

// weakAgg reports whether an untraced aggregate may be matched by name
// and shape alone: not for names BigQuery also uses for its own rewrites.
func weakAgg(o *AggOrigin) bool {
	switch o.Name {
	case "ANY_VALUE", "IF", "COUNT", "COUNTIF":
		return false
	case "ARRAY_AGG":
		return o.Shape.OrderDir != nil || o.Shape.Limit != ""
	}

	// An aggregate over another one (MAX of a subquery's SUM) still
	// names its own call.
	return true
}

// sameShape compares a SQL call with a plan call apart from columns.
func sameShape(c Call, s Shape) bool {
	return slices.Equal(c.OrderDir, s.OrderDir) && c.LimitLit == s.Limit && slices.Equal(c.Lits, s.Lits)
}

// groupBy maps an AGGREGATE step's GROUP BY keys to a GROUP BY clause and
// to the COUNT(DISTINCT x) calls they deduplicate.
func (st *stageMatch) groupBy(i int, keys []Trace) {
	var complete []Trace

	for _, k := range keys {
		if k.Complete && len(k.Cols) > 0 && k.Agg == nil {
			complete = append(complete, k)
		}
	}

	var opts []option

	if len(complete) > 0 {
		for b := range st.m.d.Blocks {
			if o, ok := st.groupIn(int32(b), i, complete); ok {
				opts = append(opts, o)
			}
		}
	}

	if len(opts) == 0 && len(complete) == 0 {
		// No key traces: the GROUP BY of the block the step's aggregates
		// matched, when there is one such block.
		if b, ok := st.affinity(i); ok {
			g := st.m.d.Groups[st.m.d.Blocks[b].Group]
			st.add(b, box(g.Span, KGroupBy, i, true))
		}

		return
	}

	st.choose(opts)
}

// affinity is the one block with a GROUP BY that step i's aggregates
// matched.
func (st *stageMatch) affinity(i int) (int32, bool) {
	var with []int32

	for b := range st.aggBlocks[i] {
		if st.m.d.Blocks[b].Group >= 0 {
			with = append(with, b)
		}
	}

	if len(with) != 1 {
		return -1, false
	}

	return with[0], true
}

// groupIn reads the keys as block b's grouping: each key is one of its
// grouping items, or the argument of exactly one DISTINCT aggregate of
// the block (its dedupe). The GROUP BY is boxed when a key is an item,
// or by affinity when every key is a dedupe.
func (st *stageMatch) groupIn(b int32, i int, keys []Trace) (option, bool) {
	d := st.m.d
	blk := d.Blocks[b]

	if blk.Group < 0 && !blk.HasAgg {
		return option{}, false
	}

	o := option{block: b}
	item := false

	for _, k := range keys {
		if !k.Distinct && blk.Group >= 0 && hasItem(d.Groups[blk.Group], k.Cols) {
			item = true

			continue
		}

		c, ok := st.m.dedupe(b, k.Cols)
		if !ok {
			return option{}, false
		}

		o.boxes = append(o.boxes, box(d.Calls[c].Span, KAggregate, i, false))
	}

	if blk.Group >= 0 {
		if a, ok := st.affinity(i); item || (ok && a == b) {
			o.boxes = append(o.boxes, box(d.Groups[blk.Group].Span, KGroupBy, i, !item))
		}
	}

	return o, true
}

func hasItem(g Group, cols []string) bool {
	return slices.ContainsFunc(g.Items, func(it []string) bool { return sameSet(it, cols) })
}

// dedupe is the one DISTINCT aggregate of block b over exactly cols.
func (m *matcher) dedupe(b int32, cols []string) (int, bool) {
	found := -1

	for i, c := range m.d.Calls {
		if c.Block != b || !c.Agg || !c.Distinct || !sameSet(c.Args, cols) {
			continue
		}

		if found >= 0 {
			return -1, false
		}

		found = i
	}

	return found, found >= 0
}

// operators are the plan's names for SQL operators and BigQuery's
// internal helpers: a COMPUTE of one draws no box.
var operators = map[string]bool{
	"EQUAL": true, "NOT_EQUAL": true, "LESS": true, "LESS_OR_EQUAL": true, "GREATER": true,
	"GREATER_OR_EQUAL": true, "AND": true, "OR": true, "NOT": true, "ADD": true, "SUBTRACT": true,
	"MULTIPLY": true, "DIVIDE": true, "NEGATE": true, "IF": true, "IS_NULL": true, "LIKE": true,
	"IN": true, "BETWEEN": true, "CAST": true,
}

// compute maps a COMPUTE step's function calls, by name and traced
// columns only.
func (st *stageMatch) compute(i int) {
	for _, d := range stepDefs(st.sv, i) {
		if d.Kind != plan.DefExpr {
			continue
		}

		x := ParseExpr(d.Expr)
		if x.Kind != XCall || operators[x.Name] || aggregates[x.Name] {
			continue
		}

		tr := st.m.t.union(st.sv.Stage, x.Args, nil)
		if !tr.Complete || len(tr.Cols) == 0 || tr.Agg != nil {
			continue
		}

		name := x.Name
		if after, ok := strings.CutPrefix(name, "SAFE."); ok {
			name = after
		}

		var cands []int

		for k, c := range st.m.d.Calls {
			if !c.Agg && c.Window == nil && c.Name == name && sameSet(c.Args, tr.Cols) {
				cands = append(cands, k)
			}
		}

		if len(cands) == 1 {
			c := st.m.d.Calls[cands[0]]
			st.add(c.Block, box(c.Span, KFunction, i, false))
		}
	}
}
