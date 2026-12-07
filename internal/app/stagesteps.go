package app

import (
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/plan"
)

// MaxTipBytes is the longest variable tooltip, cut at a rune boundary
// with "…".
const MaxTipBytes = 1 << 10

// StepSeg is a run of one plan step's text: text of one SQL kind, or one
// variable (Var ≥ 0) drawn as a chip.
type StepSeg struct {
	Text string
	Kind SQLKind
	Var  int // plan.NoVar for text
}

// VarTip is what hovering over a variable shows, in each form: under
// Names, the plan's own definition; under $n, the readable value first.
// Both go on with where it was written and its source.
type VarTip struct{ Names, Raw string }

// StepBody is one plan step for the stage panel and Exec Details: its
// substeps as text and variables, in both forms, and what each variable
// is.
type StepBody struct {
	// Raw holds each substep as the plan writes it ($n), Names with the
	// variables the plan describes replaced by readable names.
	Raw, Names [][]StepSeg
	// Tips and Order are shared by the stage's steps: each variable's
	// tooltips and its colour index (first appearance in the plan).
	Tips  map[int]VarTip
	Order map[int]int
	// Cut says what the caps left out of the step ("3 more substeps not
	// shown"), "" for nothing.
	Cut string
}

// Lines returns the substeps in the Names form or the $n form.
func (b *StepBody) Lines(names bool) [][]StepSeg {
	if names {
		return b.Names
	}

	return b.Raw
}

// Text is the step's text in a form: its substeps, one per line.
func (b *StepBody) Text(names bool) string {
	var sb strings.Builder

	for i, line := range b.Lines(names) {
		if i > 0 {
			sb.WriteByte('\n')
		}

		for _, s := range line {
			sb.WriteString(s.Text)
		}
	}

	return sb.String()
}

// StepRender renders the steps of one plan, sharing one plan.Resolver,
// so each stage is parsed and each variable explained once.
type StepRender struct {
	p    *plan.Plan
	r    *plan.Resolver
	tips map[int64]map[int]VarTip
}

// NewStepRender returns a renderer for p.
func NewStepRender(p *plan.Plan) *StepRender {
	return &StepRender{p: p, r: plan.NewResolver(p), tips: make(map[int64]map[int]VarTip)}
}

// Body renders step i of stage. False when the plan has no such step.
func (sr *StepRender) Body(stage int64, i int) (*StepBody, bool) {
	sv, ok := sr.r.Stage(stage)
	if !ok || i < 0 || i >= len(sv.Lines) {
		return nil, false
	}

	st, _ := sr.p.Stage(stage)
	tips := sr.stageTips(stage, sv)
	b := &StepBody{Tips: tips, Order: sr.r.VarOrder()}

	for _, line := range sv.Lines[i] {
		b.Raw = append(b.Raw, RawSegs(line))
		b.Names = append(b.Names, sr.nameSegs(stage, line))
	}

	if n := st.Steps[i].CutSubsteps; n > 0 {
		b.Cut = CountInt(int64(n)) + " more substeps not shown"
	}

	return b, true
}

// Lines renders step i of stage in one form, without tooltips (Exec
// Details), and returns the colour order; nil when the plan has no such
// step.
func (sr *StepRender) Lines(stage int64, i int, names bool) ([][]StepSeg, map[int]int) {
	sv, ok := sr.r.Stage(stage)
	if !ok || i < 0 || i >= len(sv.Lines) {
		return nil, nil
	}

	out := make([][]StepSeg, len(sv.Lines[i]))

	for j, line := range sv.Lines[i] {
		if names {
			out[j] = sr.nameSegs(stage, line)
		} else {
			out[j] = RawSegs(line)
		}
	}

	return out, sr.r.VarOrder()
}

// stageTips returns the tooltips of every variable shown in stage.
func (sr *StepRender) stageTips(stage int64, sv *plan.StageVars) map[int]VarTip {
	if t, ok := sr.tips[stage]; ok {
		return t
	}

	t := make(map[int]VarTip)

	for _, step := range sv.Lines {
		for _, line := range step {
			for _, pc := range line {
				if _, ok := t[pc.Var]; pc.Var != plan.NoVar && !ok {
					t[pc.Var] = sr.tip(stage, pc.Var)
				}
			}
		}
	}

	sr.tips[stage] = t

	return t
}

// tip words what variable v of stage is (both forms).
func (sr *StepRender) tip(stage int64, v int) VarTip {
	e := sr.r.Explain(stage, v)
	lines := sr.ExplainLines(e)
	body := strings.Join(lines, "\n")
	raw := body

	if l := sr.r.Label(stage, v); l != "" {
		raw = "$" + strconv.Itoa(v) + " = " + l + "\n" + body
	}

	return VarTip{Names: plan.CutText(body, MaxTipBytes), Raw: plan.CutText(raw, MaxTipBytes)}
}

// ExplainLines words an explanation, one line per hop and one for a dead
// end:
//
//	$1: word, READ in S00 from bigquery-public-data.samples.shakespeare
//	$90 := if(equal($110, 1), $1, NULL), COMPUTE in S00
//	$20: read in S02 from S00 (__stage00_output)
func (sr *StepRender) ExplainLines(e plan.Explanation) []string {
	var out []string

	for _, h := range e.Hops {
		out = append(out, hopLine(h, sr.p))
	}

	if end := sr.endLine(e); end != "" {
		out = append(out, end)
	}

	return out
}

func varName(v int) string { return "$" + strconv.Itoa(v) }

func stageShort(p *plan.Plan, id int64) string {
	if s, ok := p.Stage(id); ok {
		return plan.ShortName(s)
	}

	return "stage " + strconv.FormatInt(id, 10)
}

func hopLine(h plan.Hop, p *plan.Plan) string {
	d := h.Def
	v := varName(d.Var)

	switch d.Kind {
	case plan.DefColumn:
		col := d.Column
		if col == "" {
			col = "a column"
		}

		return v + ": " + col + ", READ in " + h.Name + " from " + d.Source
	case plan.DefStageRead:
		if d.From < 0 {
			return v + ": read in " + h.Name + " from " + d.Source
		}

		return v + ": read in " + h.Name + " from " + stageShort(p, d.From) + " (" + d.Source + ")"
	case plan.DefOtherRead:
		return v + ": read in " + h.Name + " from " + d.Source
	case plan.DefUnpack:
		return v + ": element " + strconv.Itoa(d.Index+1) + " of " + varName(d.Of) + ", " + d.StepKind + " in " + h.Name
	case plan.DefExpr:
	}

	line := d.Text + ", " + d.StepKind + " in " + h.Name
	if d.GroupKey {
		line += ", GROUP BY key"
	}

	return line
}

func (sr *StepRender) endLine(e plan.Explanation) string {
	p := sr.p
	v := varName(e.AtVar)
	at := stageShort(p, e.At)

	switch e.End {
	case plan.EndUndefined:
		return v + ": not defined in " + at + ", and the plan does not say where it comes from."
	case plan.EndNotWritten:
		return v + ": read from " + at + ", but " + at + " does not define it."
	case plan.EndInternal:
		if n := len(e.Hops); n > 0 {
			return "The plan does not describe " + e.Hops[n-1].Def.Source + "."
		}

		return "The plan does not describe where " + v + " comes from."
	case plan.EndCut:
		if sv, ok := sr.r.Stage(e.At); ok && sv.Cut.Defs > 0 {
			return v + ": not recorded: " + at + " has more than " + CountInt(plan.MaxStageVars) + " definitions."
		}

		return "… stopped after " + strconv.Itoa(len(e.Hops)) + " steps."
	case plan.EndDefined:
	}

	return ""
}

// RawSegs is a substep as the plan writes it: text highlighted as SQL,
// each variable a chip.
func RawSegs(line []plan.Piece) []StepSeg {
	var out []StepSeg

	for _, pc := range line {
		if pc.Var != plan.NoVar {
			out = append(out, StepSeg{Text: pc.Text, Var: pc.Var})

			continue
		}

		out = appendText(out, pc.Text)
	}

	return out
}

// appendText appends text highlighted as SQL.
func appendText(out []StepSeg, text string) []StepSeg {
	for _, sp := range HighlightSQL(text) {
		out = append(out, StepSeg{Text: sp.Text, Kind: sp.Kind, Var: plan.NoVar})
	}

	return out
}

// nameSegs is a substep with variables named: each variable the plan
// describes shows its label, and an item that only names its variable
// ("$310 := $10", "$20:word", "$170 := COUNT($321)") collapses to the
// variable's chip. It makes no more chips than line links (the parse
// leaves variables past plan.MaxStagePieces as text), so the Names form
// keeps that bound too.
func (sr *StepRender) nameSegs(stage int64, line []plan.Piece) []StepSeg {
	var text strings.Builder

	chips := 0

	for _, pc := range line {
		text.WriteString(pc.Text)

		if pc.Var != plan.NoVar {
			chips++
		}
	}

	var out []StepSeg

	for i, item := range plan.SplitTopLevel(text.String()) {
		if i > 0 {
			out = appendText(out, ",")
		}

		out = sr.nameItem(out, stage, item, &chips)
	}

	return out
}

// nameItem appends one top-level item of a substep, making at most
// *chips chips (and counting them off).
func (sr *StepRender) nameItem(out []StepSeg, stage int64, item string, chips *int) []StepSeg {
	body := strings.TrimLeft(item, " \t")
	lead := item[:len(item)-len(body)]

	if prefix, rest, ok := strings.Cut(body, "GROUP BY "); ok && strings.TrimSpace(prefix) == "" {
		lead += prefix + "GROUP BY "
		body = rest
	}

	if *chips > 0 {
		if v, label, ok := sr.collapse(stage, body); ok {
			*chips--
			out = appendText(out, lead)

			return append(out, StepSeg{Text: label, Var: v})
		}
	}

	out = appendText(out, lead)

	for _, pc := range plan.Pieces(body) {
		if pc.Var == plan.NoVar || *chips <= 0 {
			out = appendText(out, pc.Text)

			continue
		}

		*chips--

		t := pc.Text
		if l := sr.r.Label(stage, pc.Var); l != "" {
			t = l
		}

		out = append(out, StepSeg{Text: t, Var: pc.Var})
	}

	return out
}

// collapse reports whether item only names its variable: "$20:word"
// where $20's label is word, or "$v := expr" where expr reads as $v's
// label. It returns the variable and its label.
func (sr *StepRender) collapse(stage int64, item string) (int, string, bool) {
	item = strings.TrimSpace(item)

	ps := plan.Pieces(item)
	if len(ps) == 0 || ps[0].Var == plan.NoVar {
		return plan.NoVar, "", false
	}

	v := ps[0].Var

	label := sr.r.Label(stage, v)
	if label == "" {
		return plan.NoVar, "", false
	}

	rest := strings.TrimSpace(item[len(ps[0].Text):])

	if col, ok := strings.CutPrefix(rest, ":"); ok && strings.TrimSpace(col) == label && !strings.HasPrefix(col, "=") {
		return v, label, true
	}

	if right, ok := strings.CutPrefix(rest, ":="); ok && sr.r.Translate(stage, right, 0) == label {
		return v, label, true
	}

	return plan.NoVar, "", false
}

// StepHelp is a short help text for a step kind, in bqui's own words.
func StepHelp(kind string) string {
	if h, ok := stepHelp[kind]; ok {
		return h
	}

	return "A step BigQuery does not document."
}

var stepHelp = map[string]string{
	"READ":                  "Reads columns from a table or from an earlier stage's output. $n:name gives a column a variable; FROM names the source.",
	"WRITE":                 "Writes variables to this stage's output for later stages. BY HASH spreads rows across workers by those values.",
	"COMPUTE":               "Evaluates expressions, such as IF, CASE, casts and function calls, into new variables.",
	"FILTER":                "Keeps only the rows for which the condition holds (WHERE, HAVING, QUALIFY or a join condition).",
	"AGGREGATE":             "Groups rows (GROUP BY) and computes aggregates such as SUM and COUNT. A partial aggregate may be finished in a later stage.",
	"SORT":                  "Orders rows by the listed variables (ORDER BY).",
	"LIMIT":                 "Stops after a number of rows (LIMIT), possibly per worker before a final limit.",
	"JOIN":                  "Joins rows of two inputs on the ON condition. EACH WITH ALL sends the smaller side whole to every worker; EACH WITH EACH shuffles both sides by the join key.",
	"ANALYTIC_FUNCTION":     "Computes window functions (OVER (PARTITION BY … ORDER BY …)) such as ROW_NUMBER.",
	"USER_DEFINED_FUNCTION": "Calls a user-defined function.",
	"BUILD_JOIN_TABLE":      "Builds the lookup table of a hash join for a later JOIN step.",
}
