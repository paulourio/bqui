package plan

import (
	"strings"
)

// MaxHops is the most hops one explanation takes: stage reads, aliases
// and unpacks together.
const MaxHops = 16

// MaxLabelBytes is the longest translated label (Resolver.Label); a
// longer one falls back to the variable's "$n".
const MaxLabelBytes = 48

// maxLabelDepth bounds the nesting Label follows through other
// variables' labels.
const maxLabelDepth = 32

// maxTranslateDepth bounds Translate's nesting: label hops and call
// arguments each go one level deeper. A deeper expression is returned as
// written.
const maxTranslateDepth = 2 * maxLabelDepth

// maxTranslateBytes is the longest expression Label translates.
const maxTranslateBytes = 1 << 10

// Hop is one step of an explanation: the variable's definition in one
// stage.
type Hop struct {
	Stage int64
	Name  string // the stage's short name ("S00")
	Def   Def
}

// End says why an explanation stopped.
type End uint8

// Explanation ends.
const (
	// EndDefined: the last hop is a column read or an expression.
	EndDefined End = iota
	// EndUndefined: the last stage has no definition of the variable.
	EndUndefined
	// EndNotWritten: read from a stage's output, but that stage does not
	// define it.
	EndNotWritten
	// EndInternal: read from __SHUFFLE, __BROADCAST or an output whose
	// stage is unknown; the plan says no more.
	EndInternal
	// EndCut: MaxHops reached, a (stage, variable) pair seen twice, or no
	// definition in a stage whose definitions were cut (it may have been
	// dropped).
	EndCut
)

// Explanation is where a variable's value comes from, hop by hop.
type Explanation struct {
	Var  int
	Hops []Hop
	End  End
	At   int64 // the stage of the last hop or of the dead end
	// AtVar is the variable the walk ended on (an alias's target, an
	// unpacked element).
	AtVar int
}

// Resolver explains variables of one plan, parsing each stage at most
// once. Its memos hold at most one entry per stage and per (stage,
// variable) asked for, and die with it: make one per view.
type Resolver struct {
	p       *Plan
	stages  map[int64]*StageVars
	outputs map[string]int64
	labels  map[varKey]string
	busy    map[varKey]bool
	order   map[int]int
}

type varKey struct {
	stage int64
	v     int
}

// NewResolver returns a resolver for p (nil: one that knows no stage).
func NewResolver(p *Plan) *Resolver {
	r := &Resolver{p: p, stages: make(map[int64]*StageVars), labels: make(map[varKey]string), busy: make(map[varKey]bool)}
	if p != nil {
		r.outputs = p.stageOutputs()
	}

	return r
}

// Stage returns stage id's variables, parsed on first use.
func (r *Resolver) Stage(id int64) (*StageVars, bool) {
	if sv, ok := r.stages[id]; ok {
		return sv, true
	}

	if r.p == nil {
		return nil, false
	}

	s, ok := r.p.Stage(id)
	if !ok {
		return nil, false
	}

	sv := parseStage(s, r.outputs)
	r.stages[id] = &sv

	return &sv, true
}

func (r *Resolver) shortName(id int64) string {
	if s, ok := r.p.Stage(id); ok {
		return ShortName(s)
	}

	return ""
}

// Explain walks variable v of stage back to where its value comes from:
// a stage read continues with the same variable in the producing stage,
// an alias ("$302 := $1") with its target, an unpack ("{$301, $300} :=
// $439") with the packed variable and then, when that is a tuple ("{ {
// $290 }, { $140 } }"), with the element at the unpack's index.
func (r *Resolver) Explain(stage int64, v int) Explanation {
	w := walk{r: r, e: Explanation{Var: v}, stage: stage, v: v, index: -1, seen: make(map[varKey]bool)}

	for w.step() {
	}

	return w.e
}

// walk is one Explain in progress.
type walk struct {
	r        *Resolver
	e        Explanation
	stage    int64
	v        int
	index    int  // the tuple element an unpack wants; -1 none
	fromRead bool // the last hop read v from stage's output
	seen     map[varKey]bool
}

// step takes one hop; false when the walk has ended (w.e.End says why).
func (w *walk) step() bool {
	w.e.At, w.e.AtVar = w.stage, w.v

	k := varKey{w.stage, w.v}
	if len(w.e.Hops) >= MaxHops || w.seen[k] {
		return w.end(EndCut)
	}

	w.seen[k] = true

	sv, ok := w.r.Stage(w.stage)
	if !ok {
		return w.end(EndInternal)
	}

	d, ok := sv.Defs[w.v]
	if !ok {
		switch {
		case sv.Cut.Defs > 0:
			return w.end(EndCut)
		case w.fromRead:
			return w.end(EndNotWritten)
		}

		return w.end(EndUndefined)
	}

	w.e.Hops = append(w.e.Hops, Hop{Stage: w.stage, Name: w.r.shortName(w.stage), Def: d})
	w.fromRead = false

	return w.follow(d)
}

// follow moves the walk to what d takes its value from.
func (w *walk) follow(d Def) bool {
	switch d.Kind {
	case DefColumn:
		return w.end(EndDefined)
	case DefOtherRead:
		return w.end(EndInternal)
	case DefStageRead:
		if d.From < 0 {
			return w.end(EndInternal)
		}

		w.stage, w.fromRead = d.From, true
	case DefUnpack:
		if d.Of == NoVar {
			return w.end(EndDefined)
		}

		w.v, w.index = d.Of, d.Index
	case DefExpr:
		next, ok := d.Alias, d.Alias != NoVar
		if !ok && w.index >= 0 {
			next, ok = tupleVar(d.Expr, w.index)
			w.index = -1
		}

		if !ok {
			return w.end(EndDefined)
		}

		w.v = next
	}

	return true
}

func (w *walk) end(e End) bool {
	w.e.End = e

	return false
}

// tupleElem is the expression at position i of a tuple "{ { $290 }, { $140 } }",
// or of a list of braced tuples "{$1}, {$2}", unwrapped of a single
// pair of outer braces.
func tupleElem(expr string, i int) (string, bool) {
	if i < 0 {
		return "", false
	}

	expr = strings.TrimSpace(expr)

	inner, ok := braces(expr)
	if !ok {
		inner = expr

		for _, it := range SplitTopLevel(expr) {
			if _, braced := braces(strings.TrimSpace(it)); !braced {
				return "", false
			}
		}
	}

	items := SplitTopLevel(inner)
	if i >= len(items) {
		return "", false
	}

	el := strings.TrimSpace(items[i])
	if in, ok := braces(el); ok {
		el = strings.TrimSpace(in)
	}

	return el, el != ""
}

// tupleVar is the variable at position i of a tuple "{ { $290 }, { $140
// } }" when that element is one variable, bare or in braces.
func tupleVar(expr string, i int) (int, bool) {
	el, ok := tupleElem(expr, i)
	if !ok {
		return NoVar, false
	}

	return oneVar(el)
}

// Label is a readable name for variable v of stage, "" when the plan
// does not describe it or the name would pass MaxLabelBytes: a column's
// name ("corpus"), followed through stage reads, aliases and unpacks;
// an expression with its variables replaced by their labels
// ("SUM(word_count)"). Partial and finishing aggregates read as the
// aggregate the query wrote, and the COUNT(DISTINCT) helper "if(equal($f,
// n), X, NULL)" as X.
func (r *Resolver) Label(stage int64, v int) string {
	return r.label(stage, v, 0)
}

func (r *Resolver) label(stage int64, v, depth int) string {
	k := varKey{stage, v}
	if l, ok := r.labels[k]; ok {
		return l
	}

	if depth > maxLabelDepth || r.busy[k] {
		return ""
	}

	r.busy[k] = true
	l := r.explainLabel(r.Explain(stage, v), depth)
	delete(r.busy, k)

	if len(l) > MaxLabelBytes {
		l = ""
	}

	r.labels[k] = l

	return l
}

func (r *Resolver) explainLabel(e Explanation, depth int) string {
	if e.End != EndDefined || len(e.Hops) == 0 {
		return ""
	}

	last := e.Hops[len(e.Hops)-1]

	if last.Def.Kind == DefColumn {
		return last.Def.Column
	}

	// A label longer than MaxLabelBytes is dropped, and the rules only
	// shrink an expression this much; longer ones are not translated.
	if last.Def.Kind == DefExpr && len(last.Def.Expr) <= maxTranslateBytes {
		expr := last.Def.Expr
		if idx := pendingUnpackIndex(e.Hops); idx >= 0 {
			el, ok := tupleElem(expr, idx)
			if !ok {
				return ""
			}

			expr = el
		}

		return r.Translate(last.Stage, expr, depth+1)
	}

	return ""
}

func pendingUnpackIndex(hops []Hop) int {
	for i := len(hops) - 2; i >= 0; i-- {
		d := hops[i].Def
		switch {
		case d.Kind == DefUnpack:
			return d.Index
		case d.Kind == DefStageRead, d.Kind == DefExpr && d.Alias != NoVar:
			continue
		default:
			return -1
		}
	}

	return -1
}

// Translate rewrites an expression of stage with each variable replaced
// by its label (variables without one stay "$n"), applying Label's
// aggregate rules. depth is the nesting so far (0 from outside): label
// hops and call arguments; past maxTranslateDepth the rest of expr stays
// as written. Each argument is translated once.
func (r *Resolver) Translate(stage int64, expr string, depth int) string {
	expr = strings.TrimSpace(expr)

	if depth > maxTranslateDepth {
		return expr
	}

	if name, args, ok := call(expr); ok {
		return r.translateCall(stage, name, args, depth)
	}

	return r.substitute(stage, expr, depth)
}

// translateCall translates name(args...).
func (r *Resolver) translateCall(stage int64, name string, args []string, depth int) string {
	up := strings.ToUpper(name)

	// The COUNT(DISTINCT) helper: if(equal($flag, n), X, NULL) is X. Only
	// when the flag is BigQuery's own (it has no label): a user's
	// IF(status = 1, amount, NULL) has the same shape and keeps its
	// condition.
	if up == "IF" && len(args) == 3 && strings.TrimSpace(args[2]) == "NULL" && r.internalFlag(stage, args[0], depth) {
		return r.Translate(stage, args[1], depth)
	}

	// A finishing aggregate of a partial one reads as the partial's
	// aggregate.
	if v, ok := leadingVar(firstArg(args)); ok && finishing(up) {
		if l := r.label(stage, v, depth+1); isCall(l) {
			return l
		}
	}

	out := make([]string, len(args))
	for i, a := range args {
		out[i] = r.Translate(stage, a, depth+1)
	}

	// SUM(SUM(x)), ANY_VALUE(ANY_VALUE(x)): the second level of a
	// two-level aggregate.
	if len(out) > 0 && strings.HasPrefix(strings.ToUpper(out[0]), up+"(") {
		return out[0]
	}

	if base, ok := partialNames[up]; ok {
		name = base
	}

	return name + "(" + strings.Join(out, ", ") + ")"
}

// internalFlag reports whether cond is "equal($flag, n)" with a flag
// variable the plan gives no label: one BigQuery made, not a column or
// an expression of the query.
func (r *Resolver) internalFlag(stage int64, cond string, depth int) bool {
	name, args, ok := call(strings.TrimSpace(cond))
	if !ok || name != "equal" || len(args) != 2 {
		return false
	}

	v, ok := oneVar(args[0])

	return ok && r.label(stage, v, depth+1) == ""
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return ""
	}

	return args[0]
}

// substitute replaces each variable of expr by its label.
func (r *Resolver) substitute(stage int64, expr string, depth int) string {
	var b strings.Builder

	for _, pc := range Pieces(expr) {
		if pc.Var == NoVar {
			b.WriteString(pc.Text)

			continue
		}

		if l := r.label(stage, pc.Var, depth+1); l != "" {
			b.WriteString(l)
		} else {
			b.WriteString(pc.Text)
		}
	}

	return b.String()
}

// partialNames maps the partial aggregates BigQuery splits an aggregate
// into to the aggregate the query wrote.
var partialNames = map[string]string{
	"SHARD_ARRAY_AGG":             "ARRAY_AGG",
	"APPROX_QUANTILES_SHARD":      "APPROX_QUANTILES",
	"APPROX_COUNT_DISTINCT_SHARD": "APPROX_COUNT_DISTINCT",
}

// finishing reports whether name finishes a partial aggregate
// (ROOT_ARRAY_AGG, APPROX_QUANTILES_ROOT, SUM_OF_COUNTS).
func finishing(name string) bool {
	return strings.HasPrefix(name, "ROOT_") || strings.HasSuffix(name, "_ROOT") || name == "SUM_OF_COUNTS"
}

// isCall reports whether s starts with a function call ("COUNT(").
func isCall(s string) bool {
	i := 0
	for i < len(s) && isIdentByte(s[i]) {
		i++
	}

	return i > 0 && i < len(s) && s[i] == '(' && !isDigit(s[0])
}

// leadingVar is the variable s starts with ("$160 ORDER BY …").
func leadingVar(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return NoVar, false
	}

	v, n := varAt(s, 0)

	return v, n > 0
}

// call splits "NAME(a, b)" that spans all of s into the name and its
// top-level arguments.
func call(s string) (name string, args []string, ok bool) {
	i := 0
	for i < len(s) && isIdentByte(s[i]) {
		i++
	}

	if i == 0 || i >= len(s) || s[i] != '(' || s[len(s)-1] != ')' || isDigit(s[0]) {
		return "", nil, false
	}

	// The parenthesis at i must close at the end.
	depth := 0

	for j := i; j < len(s); j++ {
		if k := quoteEnd(s, j); k > j { // brackets in strings are text
			j = k - 1

			continue
		}

		switch s[j] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && j != len(s)-1 {
				return "", nil, false
			}
		}
	}

	inner := s[i+1 : len(s)-1]
	if strings.TrimSpace(inner) == "" {
		return s[:i], nil, true
	}

	return s[:i], SplitTopLevel(inner), true
}

// VarOrder numbers the variables of the plan by first appearance (stages
// in plan order, then steps and substeps), for one colour per variable.
// It stops after maxOrderVars variables or maxOrderBytes of substep
// text; a variable it did not reach has no entry.
func (r *Resolver) VarOrder() map[int]int {
	if r.order != nil {
		return r.order
	}

	r.order = make(map[int]int)
	if r.p == nil {
		return r.order
	}

	scanned := 0

	for _, s := range r.p.Stages {
		for _, step := range s.Steps {
			if !r.orderStep(step, &scanned) {
				return r.order
			}
		}
	}

	return r.order
}

// orderStep numbers the new variables of step; false once a bound is
// reached.
func (r *Resolver) orderStep(step Step, scanned *int) bool {
	for _, sub := range step.Substeps {
		if *scanned += len(sub); *scanned > maxOrderBytes || len(r.order) >= maxOrderVars {
			return false
		}

		for _, pc := range Pieces(sub) {
			if _, ok := r.order[pc.Var]; pc.Var != NoVar && !ok {
				r.order[pc.Var] = len(r.order)
			}
		}
	}

	return true
}

// Bounds of VarOrder's scan.
const (
	maxOrderVars  = 4_096
	maxOrderBytes = 4 << 20
)
