package sqlmap

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/plan"
)

// Bounds of one trace.
const (
	// MaxTraceDepth bounds the nested expansions of one trace; past it
	// the trace is incomplete.
	MaxTraceDepth = 32
	// MaxTraceCols bounds the column names one trace keeps; past it the
	// trace is incomplete.
	MaxTraceCols = 64
)

// Trace is what a plan variable's value derives from.
type Trace struct {
	Cols     []string // sorted, unique column names, lower case
	Complete bool     // every leaf reached a column or a literal
	Agg      *AggOrigin
	// Distinct: the value passed through a grouping-flag wrapper, which
	// BigQuery adds when it splits COUNT(DISTINCT x) from other
	// aggregates of the same block.
	Distinct bool
	Keyed    bool // the value passed through a GROUP BY key
	// Tables are the READ tables the columns come from, as the plan names
	// them (copy suffix dropped), sorted and unique.
	Tables []string
	// Foreign: a column comes from a table the SQL does not name (a
	// view's body, a table behind a function): the value cannot be the
	// statement's own and matches nothing.
	Foreign bool
}

// AggOrigin is the first phase of an aggregate: the plan's view of one
// SQL aggregate call.
type AggOrigin struct {
	Name  string // normalized SQL name: "ARRAY_AGG", "COUNT", "APPROX_QUANTILES"
	Stage int64
	Var   int
	Arg   Trace // the first phase's arguments
	Shape Shape
	// PassThrough: an ANY_VALUE BigQuery added to carry another
	// aggregate's value through a later stage; it draws no box.
	PassThrough bool
	// OverAgg: the first phase aggregates another aggregate's value (MAX
	// of a subquery's SUM), so its columns are not its SQL arguments.
	OverAgg bool
}

// Shape is what a call looks like apart from its columns.
type Shape struct {
	OrderDir []bool   // ORDER BY inside the call: true = DESC; nil when none
	Limit    string   // LIMIT inside the call
	Lits     []string // literal arguments
	Distinct bool
}

// tracer traces plan variables to columns, remembering each (stage,
// variable) for one map.
type tracer struct {
	r     *plan.Resolver
	memo  map[varKey]Trace
	busy  map[varKey]bool
	depth int
	named func(source string) bool
}

type varKey struct {
	stage int64
	v     int
}

// newTracer returns a tracer; named reports whether the SQL names a READ
// table (nil: every table counts as named).
func newTracer(r *plan.Resolver, named func(source string) bool) *tracer {
	if named == nil {
		named = func(string) bool { return true }
	}

	return &tracer{r: r, memo: make(map[varKey]Trace), busy: make(map[varKey]bool), named: named}
}

// trace returns where variable v of stage comes from.
func (t *tracer) trace(stage int64, v int) Trace {
	k := varKey{stage, v}
	if tr, ok := t.memo[k]; ok {
		return tr
	}

	if t.busy[k] || t.depth >= MaxTraceDepth {
		return Trace{}
	}

	t.busy[k] = true
	t.depth++

	tr := t.explain(stage, v)

	t.depth--
	delete(t.busy, k)
	t.memo[k] = tr

	return tr
}

// explain follows v through stage reads, aliases and unpacks to its
// definition, then traces that definition.
func (t *tracer) explain(stage int64, v int) Trace {
	e := t.r.Explain(stage, v)
	if e.End != plan.EndDefined || len(e.Hops) == 0 {
		return Trace{}
	}

	keyed := false
	for _, h := range e.Hops {
		keyed = keyed || h.Def.GroupKey
	}

	last := e.Hops[len(e.Hops)-1]

	var tr Trace

	switch last.Def.Kind {
	case plan.DefColumn:
		if c := strings.ToLower(last.Def.Column); c != "" {
			src := tableName(last.Def.Source)
			tr = Trace{Cols: []string{c}, Complete: true, Tables: []string{src}, Foreign: !t.named(last.Def.Source)}
		}
	case plan.DefExpr:
		tr = t.expr(last.Stage, last.Def.Var, ParseExpr(last.Def.Expr))
	default:
		// A tuple element left unresolved: nothing to trace.
	}

	tr.Keyed = tr.Keyed || keyed

	return tr
}

// expr traces one expression of stage; v is the variable it defines.
func (t *tracer) expr(stage int64, v int, x *Expr) Trace {
	switch x.Kind {
	case XVar:
		return t.trace(stage, x.Var)
	case XLit:
		return Trace{Complete: true}
	case XTuple:
		return t.union(stage, x.Args, nil)
	case XCall:
		return t.call(stage, v, x)
	default:
		return Trace{}
	}
}

// union is the trace of several expressions: their columns together,
// complete when all are.
func (t *tracer) union(stage int64, xs []*Expr, order []OrderItem) Trace {
	all := slices.Clone(xs)

	for _, it := range order {
		if it.X != nil {
			all = append(all, it.X)
		}
	}

	u := Trace{Complete: true}

	for _, x := range all {
		tr := t.expr(stage, plan.NoVar, x)
		u.Cols = append(u.Cols, tr.Cols...)
		u.Complete = u.Complete && tr.Complete
		u.Distinct = u.Distinct || tr.Distinct
		u.Keyed = u.Keyed || tr.Keyed
		u.Foreign = u.Foreign || tr.Foreign
		u.Tables = append(u.Tables, tr.Tables...)

		if u.Agg == nil {
			u.Agg = tr.Agg
		}
	}

	u.Cols = sortUnique(u.Cols)
	u.Tables = sortUnique(u.Tables)

	if len(u.Cols) > MaxTraceCols {
		u.Cols, u.Complete = u.Cols[:MaxTraceCols], false
	}

	return u
}

// call traces a call: a grouping-flag wrapper is transparent, an
// aggregate starts or finishes an AggOrigin, anything else unites its
// arguments.
func (t *tracer) call(stage int64, v int, x *Expr) Trace {
	if inner, ok := t.flagWrapper(stage, x); ok {
		tr := t.expr(stage, plan.NoVar, inner)
		tr.Distinct = true

		return tr
	}

	name, phase := normAgg(x.Name)
	if !aggregates[name] {
		return t.union(stage, x.Args, nil)
	}

	arg := t.union(stage, x.Args, x.Order)
	if strings.EqualFold(x.Name, "COUNT_STAR") {
		arg = Trace{Cols: []string{"*"}, Complete: true}
	}

	if inner := arg.Agg; inner != nil {
		switch {
		case inner.PassThrough:
			return Trace{Agg: inner, Complete: false, Foreign: inner.Arg.Foreign}
		case finishes(x.Name, name, phase, inner.Name):
			a := inner.Arg

			return Trace{
				Cols: a.Cols, Complete: a.Complete, Agg: inner, Distinct: a.Distinct, Keyed: a.Keyed,
				Tables: a.Tables, Foreign: a.Foreign,
			}
		case name == "ANY_VALUE":
			pass := *inner
			pass.PassThrough = true

			return Trace{Agg: &pass, Foreign: inner.Arg.Foreign}
		}
	}

	o := &AggOrigin{Name: name, Stage: stage, Var: v, Shape: shapeOf(x), OverAgg: arg.Agg != nil}
	arg.Agg = nil
	o.Arg = arg

	return Trace{Cols: arg.Cols, Complete: arg.Complete, Agg: o, Tables: arg.Tables, Foreign: arg.Foreign}
}

// tableName is a READ source without backticks or the copy suffix a
// plan gives a table read twice in a stage.
func tableName(source string) string {
	return readCopy.ReplaceAllString(strings.ReplaceAll(source, "`", ""), "")
}

// flagWrapper recognizes if(equal($g, <int>), x, NULL) where $g traces to
// nothing: BigQuery's grouping-set flag, not the user's IF.
func (t *tracer) flagWrapper(stage int64, x *Expr) (*Expr, bool) {
	if x.Name != "IF" || len(x.Args) != 3 {
		return nil, false
	}

	cond, null := x.Args[0], x.Args[2]
	if cond.Kind != XCall || cond.Name != "EQUAL" || len(cond.Args) != 2 || null.Kind != XLit || null.Lit != "NULL" {
		return nil, false
	}

	g, lit := cond.Args[0], cond.Args[1]
	if g.Kind != XVar || lit.Kind != XLit {
		return nil, false
	}

	if e := t.r.Explain(stage, g.Var); e.End == plan.EndDefined {
		return nil, false
	}

	return x.Args[1], true
}

func shapeOf(x *Expr) Shape {
	s := Shape{Limit: x.Limit, Distinct: x.Distinct}

	if x.Order != nil {
		s.OrderDir = make([]bool, 0, len(x.Order))
		for _, it := range x.Order {
			s.OrderDir = append(s.OrderDir, it.Desc)
		}
	}

	for _, a := range x.Args {
		if a.Kind == XLit {
			s.Lits = append(s.Lits, a.Lit)
		}
	}

	return s
}

// normAgg strips the phase markers of a two-phase aggregate's name:
// SHARD_ and ROOT_ prefixes, _SHARD, _ROOT, _PARTIAL and _MERGE suffixes;
// SUM_OF_COUNTS finishes COUNT. phase is true when a marker was removed.
func normAgg(name string) (string, bool) {
	n := strings.ToUpper(name)

	switch {
	case n == "SUM_OF_COUNTS":
		return "COUNT", true
	case n == "COUNT_STAR":
		return "COUNT", false
	case strings.HasSuffix(n, "STRING_ARRAY_AGG"):
		// MULTI_KEY_STRING_ARRAY_AGG finishes a STRING_AGG, whose first
		// phase the plan calls SHARD_ARRAY_AGG.
		return "ARRAY_AGG", true
	}

	for _, p := range []string{"SHARD_", "ROOT_"} {
		if s, ok := strings.CutPrefix(n, p); ok {
			return s, true
		}
	}

	for _, p := range []string{"_SHARD", "_ROOT", "_PARTIAL", "_MERGE"} {
		if s, ok := strings.CutSuffix(n, p); ok {
			return s, true
		}
	}

	return n, false
}

// finishes reports whether a call named raw (normalized name, phase)
// over an aggregate named inner is that aggregate's later phase rather
// than a new aggregate.
func finishes(raw, name string, phase bool, inner string) bool {
	raw = strings.ToUpper(raw)

	switch {
	case raw == "SUM_OF_COUNTS":
		return inner == "COUNT" || inner == "COUNTIF"
	case strings.HasSuffix(raw, "STRING_ARRAY_AGG"):
		return inner == "ARRAY_AGG"
	case phase:
		return name == inner && !strings.HasPrefix(raw, "SHARD_") && !strings.HasSuffix(raw, "_SHARD")
	case name == inner:
		// SUM over SUM, MIN over MIN, MAX over MAX, ANY_VALUE over
		// ANY_VALUE: one aggregate split over levels.
		return name == "SUM" || name == "MIN" || name == "MAX" || name == "ANY_VALUE"
	}

	return false
}
