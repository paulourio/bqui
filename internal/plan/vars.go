package plan

import (
	"slices"
	"strconv"
	"strings"
)

// NoVar marks a Piece of plain text, or a Def field that names no
// variable.
const NoVar = -1

// Bounds on what ParseStage records of one stage.
const (
	// MaxStagePieces is the variable pieces linked per stage; later "$n"
	// stay plain text (VarCut.Pieces counts them).
	MaxStagePieces = 20_000
	// MaxStageVars is the definitions recorded per stage; later ones are
	// dropped (VarCut.Defs counts them).
	MaxStageVars = 4_096
	// MaxDefBytes is the bytes kept of Def.Text, cut at a rune boundary
	// and ended with "…".
	MaxDefBytes = 512
	// MaxVarDigits is the most digits a variable number has: "$" followed
	// by more digits is text.
	MaxVarDigits = 9
)

// Piece is a run of substep text: plain text, or one $n variable.
type Piece struct {
	Text string // as shown; "$90" for a variable
	Var  int    // the variable's number; NoVar for plain text
}

// Pieces splits a substep into plain text and variables: "$" followed by
// 1 to MaxVarDigits digits (and no further digit) is a variable, anything
// else is text. The pieces' texts concatenate back to substep.
func Pieces(substep string) []Piece {
	var out []Piece

	text := 0 // where the current plain run starts

	for i := 0; i < len(substep); {
		if j := quoteEnd(substep, i); j > i { // '$100' in a string is text
			i = j

			continue
		}

		v, n := varAt(substep, i)
		if n == 0 {
			i++

			continue
		}

		if text < i {
			out = append(out, Piece{Text: substep[text:i], Var: NoVar})
		}

		out = append(out, Piece{Text: substep[i : i+n], Var: v})
		i += n
		text = i
	}

	if text < len(substep) {
		out = append(out, Piece{Text: substep[text:], Var: NoVar})
	}

	return out
}

// varAt reads a variable at s[i:]: its number and length, or 0 length
// when s[i:] does not start with one.
func varAt(s string, i int) (v, n int) {
	if s[i] != '$' {
		return 0, 0
	}

	j := i + 1
	for j < len(s) && isDigit(s[j]) {
		j++
	}

	digits := j - i - 1
	if digits == 0 || digits > MaxVarDigits {
		return 0, 0
	}

	v, err := strconv.Atoi(s[i+1 : j])
	if err != nil {
		return 0, 0
	}

	return v, j - i
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isIdentByte(c byte) bool {
	return c == '_' || isDigit(c) || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// DefKind says where a variable's value comes from in one stage.
type DefKind uint8

// Definition kinds.
const (
	// DefExpr is "$90 := if(...)" in AGGREGATE, COMPUTE, JOIN,
	// ANALYTIC_FUNCTION, BUILD_JOIN_TABLE and other steps.
	DefExpr DefKind = iota
	// DefColumn is "$1:corpus" in a READ from a table.
	DefColumn
	// DefStageRead is "$20" in a READ from __stageNN_output.
	DefStageRead
	// DefOtherRead is "$254" in a READ from another internal source
	// (__SHUFFLE1, __BROADCAST0).
	DefOtherRead
	// DefUnpack is "$301" in "{$301, $300} := $439": one element of $439.
	DefUnpack
)

// Def is what one variable is in one stage.
type Def struct {
	Var      int
	Kind     DefKind
	Step     int // index of the defining step in Stage.Steps
	Substep  int // index of the substep in that step
	StepKind string
	// Text is the definition for DefExpr and DefUnpack ("$90 :=
	// if(equal($110, 1), $1, NULL)"), at most MaxDefBytes.
	Text string
	// Raw is the whole substep the definition came from (cut only at
	// MaxSubstepBytes); it shares the stage's memory.
	Raw string
	// Expr is the right side of a DefExpr ("if(equal($110, 1), $1,
	// NULL)"), uncut; "" for other kinds.
	Expr   string
	Column string // DefColumn: "corpus" (may be "")
	Source string // the READ's FROM: a table, "__stage00_output", "__SHUFFLE1"
	From   int64  // DefStageRead: the producing stage's ID; -1 when unknown
	Alias  int    // DefExpr whose right side is one bare variable ("$302 := $1"): 1; else NoVar
	Of     int    // DefUnpack: the packed variable (439); else NoVar
	Index  int    // DefUnpack: its position in the braces (0-based); else -1
	// GroupKey marks a definition in a "GROUP BY" substep.
	GroupKey bool
}

// Read is one READ step of a stage.
type Read struct {
	Step   int
	Source string // the FROM, as sent ("" when the step names none)
	Table  bool   // Source is a table (IsTable)
	Stage  int64  // the stage whose output it reads; -1 otherwise
}

// VarCut counts what ParseStage's bounds left out of a stage (zero:
// nothing).
type VarCut struct {
	Pieces int // variables shown as plain text past MaxStagePieces
	Defs   int // definitions not recorded past MaxStageVars
}

// StageVars is one stage's variables.
type StageVars struct {
	Stage int64
	// Lines holds each step's substeps as pieces: step → substep →
	// pieces. Past MaxStagePieces, variables are plain text.
	Lines [][][]Piece
	// Defs is each variable's first definition in step order.
	Defs map[int]Def
	// Writes maps each WRITE target to the variables written to it.
	Writes map[string][]int
	// Reads are the stage's READ steps, in step order.
	Reads []Read
	Cut   VarCut
}

// IsTable reports whether a READ source names a table: not empty and not
// one of BigQuery's internal sources, which start with "__".
func IsTable(source string) bool {
	return source != "" && !strings.HasPrefix(source, "__")
}

// ShortName is a stage's name up to its colon: "S00" for "S00: Input".
func ShortName(s Stage) string {
	if i := strings.IndexByte(s.Name, ':'); i >= 0 {
		return strings.TrimSpace(s.Name[:i])
	}

	return s.Name
}

// stageOutputs maps each "__stageNN_output" a WRITE names to the writing
// stage (the first one when several do).
func (p *Plan) stageOutputs() map[string]int64 {
	out := make(map[string]int64)

	for _, s := range p.Stages {
		for _, step := range s.Steps {
			if step.Kind != "WRITE" {
				continue
			}

			for _, sub := range step.Substeps {
				if name := writeTarget(sub); name != "" {
					if _, ok := out[name]; !ok {
						out[name] = s.ID
					}
				}
			}
		}
	}

	return out
}

// ParseStage parses the variables of stage id. False when the plan has no
// such stage.
func (p *Plan) ParseStage(id int64) (StageVars, bool) {
	s, ok := p.Stage(id)
	if !ok {
		return StageVars{}, false
	}

	return parseStage(s, p.stageOutputs()), true
}

// stageParse is one stage's parse in progress.
type stageParse struct {
	sv      StageVars
	stage   Stage
	outputs map[string]int64
	linked  int // variable pieces linked so far
}

func parseStage(s Stage, outputs map[string]int64) StageVars {
	ps := &stageParse{
		sv:      StageVars{Stage: s.ID, Defs: make(map[int]Def), Writes: make(map[string][]int), Lines: make([][][]Piece, len(s.Steps))},
		stage:   s,
		outputs: outputs,
	}

	for i, step := range s.Steps {
		ps.sv.Lines[i] = make([][]Piece, len(step.Substeps))
		for j, sub := range step.Substeps {
			ps.sv.Lines[i][j] = ps.pieces(sub)
		}

		switch step.Kind {
		case "READ":
			ps.read(i, step)
		case "WRITE":
			ps.write(step)
		default:
			ps.exprs(i, step)
		}
	}

	return ps.sv
}

// pieces splits sub, turning variables past MaxStagePieces into text.
func (ps *stageParse) pieces(sub string) []Piece {
	out := Pieces(sub)

	for k := range out {
		if out[k].Var == NoVar {
			continue
		}

		if ps.linked >= MaxStagePieces {
			out[k].Var = NoVar
			ps.sv.Cut.Pieces++

			continue
		}

		ps.linked++
	}

	return out
}

// define records d unless v already has a definition or the stage has
// MaxStageVars of them.
func (ps *stageParse) define(d Def) {
	if _, ok := ps.sv.Defs[d.Var]; ok {
		return
	}

	if len(ps.sv.Defs) >= MaxStageVars {
		ps.sv.Cut.Defs++

		return
	}

	ps.sv.Defs[d.Var] = d
}

// read records a READ step: its source, and a definition per variable of
// its binding lists ("$1:corpus, $2").
func (ps *stageParse) read(i int, step Step) {
	r := Read{Step: i, Stage: -1}

	for _, sub := range step.Substeps {
		if src, ok := strings.CutPrefix(strings.TrimSpace(sub), "FROM "); ok {
			r.Source = strings.TrimSpace(src)

			break
		}
	}

	r.Table = IsTable(r.Source)
	kind := DefOtherRead

	switch {
	case r.Table:
		kind = DefColumn
	case isStageOutput(r.Source):
		kind = DefStageRead
		r.Stage = ps.producer(r.Source)
	}

	ps.sv.Reads = append(ps.sv.Reads, r)

	for j, sub := range step.Substeps {
		t := strings.TrimSpace(sub)
		if strings.HasPrefix(t, "FROM ") || strings.HasPrefix(t, "WHERE ") {
			continue
		}

		base := Def{Kind: kind, Step: i, Substep: j, StepKind: step.Kind, Raw: sub, Source: r.Source, From: -1, Alias: NoVar, Of: NoVar, Index: -1}
		if kind == DefStageRead {
			base.From = r.Stage
		}

		ps.bindings(base, sub)
	}
}

// bindings records one definition per item of a READ binding list
// ("$1:corpus, $2"), each a copy of base.
func (ps *stageParse) bindings(base Def, sub string) {
	for _, item := range SplitTopLevel(sub) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		v, n := varAt(item, 0)
		if n == 0 {
			continue
		}

		d := base
		d.Var = v

		if rest, ok := strings.CutPrefix(item[n:], ":"); ok {
			d.Column = strings.TrimSpace(rest)
		}

		ps.define(d)
	}
}

// isStageOutput reports whether source is a stage's output
// ("__stage0A_output").
func isStageOutput(source string) bool {
	return strings.HasPrefix(source, "__stage") && strings.HasSuffix(source, "_output")
}

// producer is the stage whose output source is: the stage whose WRITE
// names it, else the hex number in its name when that is one of the
// reader's inputs, else -1.
func (ps *stageParse) producer(source string) int64 {
	if id, ok := ps.outputs[source]; ok {
		return id
	}

	hex := strings.TrimSuffix(strings.TrimPrefix(source, "__stage"), "_output")
	if id, err := strconv.ParseInt(hex, 16, 64); err == nil {
		if slices.Contains(ps.stage.Inputs, id) {
			return id
		}
	}

	return -1
}

// write records a WRITE step's targets and the variables written to
// each: "TO <name>" in its own substep names the target of the lists
// before it; "$1, $2 TO <name>" names it inline.
func (ps *stageParse) write(step Step) {
	var vars []int

	for _, sub := range step.Substeps {
		t := strings.TrimSpace(sub)
		if strings.HasPrefix(t, "BY ") {
			continue
		}

		if name := writeTarget(t); name != "" {
			if head, _, ok := cutTopLevel(t, " TO "); ok {
				vars = append(vars, listVars(head)...)
			}

			ps.sv.Writes[name] = append(ps.sv.Writes[name], vars...)
			vars = nil

			continue
		}

		vars = append(vars, listVars(t)...)
	}
}

// writeTarget is the target a WRITE substep names ("TO __stage00_output"
// or "$1 TO __stage00_output BY HASH($1)"), "" for none.
func writeTarget(sub string) string {
	t := strings.TrimSpace(sub)

	rest, ok := strings.CutPrefix(t, "TO ")
	if !ok {
		if _, after, found := cutTopLevel(t, " TO "); found {
			rest, ok = after, true
		}
	}

	if !ok {
		return ""
	}

	rest = strings.TrimSpace(rest)
	if i := strings.IndexByte(rest, ' '); i >= 0 {
		rest = rest[:i]
	}

	return rest
}

// listVars returns the variables of a top-level list ("$1, $2"), in
// order, ignoring items that are not one variable.
func listVars(list string) []int {
	var out []int

	for _, item := range SplitTopLevel(list) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		if v, n := varAt(item, 0); n > 0 && n == len(item) {
			out = append(out, v)
		}
	}

	return out
}

// exprs records the definitions of a step that computes ("$90 := …").
func (ps *stageParse) exprs(i int, step Step) {
	for j, sub := range step.Substeps {
		group := false

		for _, item := range SplitTopLevel(sub) {
			item = strings.TrimSpace(item)

			if rest, ok := strings.CutPrefix(item, "GROUP BY "); ok {
				group, item = true, strings.TrimSpace(rest)
			}

			ps.assign(Def{Step: i, Substep: j, StepKind: step.Kind, Raw: sub, From: -1, Alias: NoVar, Of: NoVar, Index: -1, GroupKey: group}, item)
		}
	}
}

// assign records the definitions of one item "$90 := …" or "{$1, $2} :=
// $3", each a copy of base; an item without ":=" defines nothing.
func (ps *stageParse) assign(base Def, item string) {
	left, right, ok := cutTopLevel(item, ":=")
	if !ok {
		return
	}

	left, right = strings.TrimSpace(left), strings.TrimSpace(right)
	text := CutText(item, MaxDefBytes)

	if inner, isTuple := braces(left); isTuple {
		of, _ := oneVar(right)

		for k, el := range SplitTopLevel(inner) {
			if v, isVar := oneVar(el); isVar {
				d := base
				d.Var, d.Kind, d.Of, d.Index, d.Text = v, DefUnpack, of, k, text
				ps.define(d)
			}
		}

		return
	}

	v, ok := oneVar(left)
	if !ok {
		return
	}

	d := base
	d.Var, d.Kind, d.Text, d.Expr = v, DefExpr, text, right
	d.Alias, _ = oneVar(right)
	ps.define(d)
}

// oneVar reports whether s, trimmed, is exactly one variable, and which.
func oneVar(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return NoVar, false
	}

	v, n := varAt(s, 0)
	if n == 0 || n != len(s) {
		return NoVar, false
	}

	return v, true
}

// braces returns what is inside "{ … }", and whether s is so wrapped: its
// first "{" closes at its last byte ("{$1}, {$2}" is two tuples, not
// one).
func braces(s string) (string, bool) {
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return "", false
	}

	depth := 0

	for i := 0; i < len(s); i++ {
		if j := quoteEnd(s, i); j > i {
			i = j - 1

			continue
		}

		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 && i < len(s)-1 {
				return "", false
			}
		}
	}

	return s[1 : len(s)-1], depth == 0
}

// SplitTopLevel splits s on commas outside (), {}, [] and the <> that
// directly follows an identifier (ARRAY<…>, STRUCT<a INT64, b STRING>).
// A closer without its opener leaves the depth at 0. One pass, no
// backtracking.
func SplitTopLevel(s string) []string {
	var (
		out   []string
		open  []byte // the openers in force, innermost last
		start int
		word  int // where the identifier ending at i starts
	)

	for i := 0; i < len(s); i++ {
		c := s[i]

		if j := quoteEnd(s, i); j > i { // commas and brackets in strings are text
			i, word = j-1, j

			continue
		}

		switch c {
		case '(', '{', '[':
			open = append(open, c)
		case '<':
			if isTypeName(s[word:i]) {
				open = append(open, c)
			}
		case '>':
			if n := len(open); n > 0 && open[n-1] == '<' {
				open = open[:n-1]
			}
		case ')', '}', ']':
			open = closeBracket(open, c)
		case ',':
			if len(open) == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}

		if !isIdentByte(c) {
			word = i + 1
		}
	}

	return append(out, s[start:])
}

// closeBracket pops the opener that c closes, and any type list "<" left
// open inside it; a closer without its opener changes nothing.
func closeBracket(open []byte, c byte) []byte {
	want := byte('(')

	switch c {
	case '}':
		want = '{'
	case ']':
		want = '['
	}

	for i, o := range slices.Backward(open) {
		switch o {
		case want:
			return open[:i]
		case '<':
			continue
		default:
			return open
		}
	}

	return open
}

// isTypeName reports whether word, the identifier right before a "<",
// names a parameterized type (ARRAY, STRUCT, RANGE): upper case and not a
// number, so "$1<$2" and "a < b" stay comparisons.
func isTypeName(word string) bool {
	switch word {
	case "ARRAY", "STRUCT", "RANGE":
		return true
	}

	return false
}

// quoteEnd is the index just past the quoted run that starts at s[i]
// ('…' or "…" with backslash escapes, triple-quoted strings, which may
// hold single quotes, and `…`), len(s) when it does not close; i when
// s[i] opens none.
func quoteEnd(s string, i int) int {
	q := s[i]
	if q != '\'' && q != '"' && q != '`' {
		return i
	}

	delim := s[i : i+1]
	if q != '`' && strings.HasPrefix(s[i:], strings.Repeat(delim, 3)) {
		delim = strings.Repeat(delim, 3)
	}

	for j := i + len(delim); j < len(s); j++ {
		switch {
		case s[j] == '\\':
			j++
		case strings.HasPrefix(s[j:], delim):
			return j + len(delim)
		}
	}

	return len(s)
}

// cutTopLevel cuts s around the first sep that lies outside brackets and
// quotes.
func cutTopLevel(s, sep string) (before, after string, found bool) {
	depth := 0

	for i := 0; i < len(s); i++ {
		if j := quoteEnd(s, i); j > i {
			i = j - 1

			continue
		}

		switch s[i] {
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth = max(depth-1, 0)
		default:
			if depth == 0 && strings.HasPrefix(s[i:], sep) {
				return s[:i], s[i+len(sep):], true
			}
		}
	}

	return s, "", false
}
