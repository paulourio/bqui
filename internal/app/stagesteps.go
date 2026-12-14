package app

import (
	"sort"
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
	// Tip is, for text, the decoded value on hover; for a chip, the
	// decoded numbers its label hides, added to its variable's tooltip
	// ("" none).
	Tip string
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
	// types answers column types for literal tooltips (nil: none);
	// varTypes memoises each variable's type, litTips counts the
	// tooltips each stage has made.
	types    ColumnTypes
	varTypes map[stageVar]Temporal
	litTips  map[int64]int
}

type stageVar struct {
	stage int64
	v     int
}

// NewStepRender returns a renderer for p; types (nil: none) gives the
// column types that decide which numbers get a decoded tooltip.
func NewStepRender(p *plan.Plan, types ColumnTypes) *StepRender {
	return &StepRender{
		p: p, r: plan.NewResolver(p), tips: make(map[int64]map[int]VarTip),
		types: types, varTypes: make(map[stageVar]Temporal), litTips: make(map[int64]int),
	}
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
		lits := sr.literalTips(stage, lineText(line))
		b.Raw = append(b.Raw, rawSegs(line, lits))
		b.Names = append(b.Names, sr.nameSegs(stage, line, lits))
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
			out[j] = sr.nameSegs(stage, line, nil)
		} else {
			out[j] = RawSegs(line)
		}
	}

	return out, sr.r.VarOrder()
}

// FormatStep formats step i of stage in the Names or $n form, with its kind on
// the first line followed by its substeps.
func (sr *StepRender) FormatStep(stage int64, i int, names bool) string {
	if sr == nil || sr.p == nil {
		return ""
	}

	st, ok := sr.p.Stage(stage)
	if !ok || i < 0 || i >= len(st.Steps) {
		return ""
	}

	if !names {
		return FormatPlanStep(st.Steps[i])
	}

	lines, _ := sr.Lines(stage, i, true)
	if lines == nil {
		return FormatPlanStep(st.Steps[i])
	}

	subs := make([]string, len(lines))
	for j, line := range lines {
		var sb strings.Builder
		for _, seg := range line {
			sb.WriteString(seg.Text)
		}

		subs[j] = sb.String()
	}

	return formatStepLines(st.Steps[i].Kind, subs)
}

// FormatStageSteps formats every step of stage in the Names or $n form,
// separated by blank lines.
func (sr *StepRender) FormatStageSteps(stage int64, names bool) string {
	if sr == nil || sr.p == nil {
		return ""
	}

	st, ok := sr.p.Stage(stage)
	if !ok || len(st.Steps) == 0 {
		return ""
	}

	if !names {
		return FormatStageSteps(st)
	}

	parts := make([]string, 0, len(st.Steps))
	for i := range st.Steps {
		if s := sr.FormatStep(stage, i, true); s != "" {
			parts = append(parts, s)
		}
	}

	return strings.Join(parts, "\n\n")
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
func RawSegs(line []plan.Piece) []StepSeg { return rawSegs(line, nil) }

// rawSegs is RawSegs with the numbers at lits (offsets into the line's
// text) carrying their tooltips.
func rawSegs(line []plan.Piece, lits []litTip) []StepSeg {
	var out []StepSeg

	off := 0

	for _, pc := range line {
		if pc.Var != plan.NoVar {
			out = append(out, StepSeg{Text: pc.Text, Var: pc.Var})
		} else {
			out = appendTextAt(out, pc.Text, off, lits)
		}

		off += len(pc.Text)
	}

	return out
}

// lineText is a substep's text, its pieces joined.
func lineText(line []plan.Piece) string {
	var sb strings.Builder

	for _, pc := range line {
		sb.WriteString(pc.Text)
	}

	return sb.String()
}

// appendText appends text highlighted as SQL.
func appendText(out []StepSeg, text string) []StepSeg {
	return appendTip(out, text, "")
}

func appendTip(out []StepSeg, text, tip string) []StepSeg {
	for _, sp := range HighlightSQL(text) {
		out = append(out, StepSeg{Text: sp.Text, Kind: sp.Kind, Var: plan.NoVar, Tip: tip})
	}

	return out
}

// appendTextAt appends text, which starts at offset off of its line,
// highlighted as SQL, cut at each number of lits it holds so that the
// number's segments carry its tooltip ("-3654" highlights as "-" and
// "3654": both carry it). The text appended equals text.
func appendTextAt(out []StepSeg, text string, off int, lits []litTip) []StepSeg {
	end := off + len(text)
	i := sort.Search(len(lits), func(i int) bool { return lits[i].End > off })
	at := off // how far text is appended

	for ; i < len(lits) && lits[i].Start < end; i++ {
		l := lits[i]
		from, to := max(l.Start, at), min(l.End, end)

		if from > at {
			out = appendText(out, text[at-off:from-off])
		}

		if to > from {
			out = appendTip(out, text[from-off:to-off], l.Tip)
			at = to
		}
	}

	if at < end {
		out = appendText(out, text[at-off:])
	}

	return out
}

// nameSegs is a substep with variables named: each variable the plan
// describes shows its label, and an item that only names its variable
// ("$310 := $10", "$20:word", "$170 := COUNT($321)") collapses to the
// variable's chip. It makes no more chips than line links (the parse
// leaves variables past plan.MaxStagePieces as text), so the Names form
// keeps that bound too. The numbers at lits carry their tooltips, except
// inside an item collapsed to a chip.
func (sr *StepRender) nameSegs(stage int64, line []plan.Piece, lits []litTip) []StepSeg {
	var text strings.Builder

	chips := 0

	for _, pc := range line {
		text.WriteString(pc.Text)

		if pc.Var != plan.NoVar {
			chips++
		}
	}

	var out []StepSeg

	off := 0 // the item's offset: items are joined by single commas

	for i, item := range plan.SplitTopLevel(text.String()) {
		if i > 0 {
			out = appendText(out, ",")
			off++
		}

		out = sr.nameItem(out, stage, item, off, lits, &chips)
		off += len(item)
	}

	return out
}

// nameItem appends one top-level item of a substep, which starts at
// offset off of its line, making at most *chips chips (and counting them
// off).
func (sr *StepRender) nameItem(out []StepSeg, stage int64, item string, off int, lits []litTip, chips *int) []StepSeg {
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
			from := off + len(lead)

			return append(out, StepSeg{Text: label, Var: v, Tip: hiddenTips(lits, from, from+len(body))})
		}
	}

	out = appendTextAt(out, lead, off, lits)
	off += len(lead)

	for _, pc := range plan.Pieces(body) {
		at := off
		off += len(pc.Text)

		if pc.Var == plan.NoVar || *chips <= 0 {
			out = appendTextAt(out, pc.Text, at, lits)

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

// hiddenTips lists the numbers of lits inside [from, to), which a chip
// hides, one line each ("20123 = DATE 2025-02-04"), at most MaxTipBytes.
func hiddenTips(lits []litTip, from, to int) string {
	var sb strings.Builder

	i := sort.Search(len(lits), func(i int) bool { return lits[i].Start >= from })

	for ; i < len(lits) && lits[i].End <= to; i++ {
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}

		sb.WriteString(lits[i].Text + " = " + lits[i].Tip)

		if sb.Len() > MaxTipBytes {
			break
		}
	}

	return plan.CutText(sb.String(), MaxTipBytes)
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
