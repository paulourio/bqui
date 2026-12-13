package lineage

import (
	"context"
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlorder"
)

type node = googlesql.ASTNode

// walker collects the facts of one parse. It lives only inside the
// ParseScript callback and keeps no node after it returns.
type walker struct {
	sql     string
	base    int // where the statement starts in sql (a batch)
	f       *facts
	visited int        // syntax nodes visited, for MaxWalkNodes
	depth   int        // recursion depth, for MaxWalkDepth
	frame   int32      // current facts.frames index; -1 at top level
	fdepth  uint8      // current frame depth
	lit     int        // 0 for the statement text, 1 inside a literal
	seq     int32      // the current statement's pre-order number
	stop    Cut        // set when a walk bound is crossed: every helper returns at once
	u       *unit      // the unit being built
	sk      *sink      // where reads go
	litMap  litMap     // maps offsets in a literal to the outer text (lit > 0)
	keep    func(unit) // receives each finished unit
	kept    int        // units kept so far
	litSeq  int32      // inside a literal, its EXECUTE IMMEDIATE's number
	pending []literal  // EXECUTE IMMEDIATE literals to parse after this parse
	locals  []ref      // declarations in this block body or handler; nil outside blocks
}

// literal is an EXECUTE IMMEDIATE string literal waiting for its parse:
// the parser lock is not reentrant, so it runs after the outer parse.
type literal struct {
	placeholder int    // index in facts.units of the EXECUTE IMMEDIATE box
	sql         string // the literal's value, escapes applied
	frame       int32
	fdepth      uint8
	src         string // the literal as written, quotes included
	srcStart    int32  // where it starts in the outer text
	seq         int32  // the EXECUTE IMMEDIATE's number, which its statements share
}

// parse builds the facts of one statement text, its EXECUTE IMMEDIATE
// literals included.
func parse(text string) *facts {
	f, _ := parseCtx(context.Background(), text)

	return f
}

// parseCtx is parse, checking ctx before each literal parse: on cancel it
// returns ctx.Err() and facts that must not be kept.
func parseCtx(ctx context.Context, text string) (*facts, error) {
	f := &facts{parses: 1}
	w := &walker{sql: text, f: f, frame: -1}
	w.keep = func(u unit) { f.units = append(f.units, u) }

	if !w.run(text) {
		return &facts{count: 1, failed: true, parses: 1}, nil
	}

	w.done()

	return withLiterals(ctx, f, w.pending)
}

// done records the walk's totals in its facts.
func (w *walker) done() {
	w.f.count = max(w.seq, 1)
	w.f.walked = w.visited
	w.f.cut = w.stop
}

// withLiterals parses f's pending EXECUTE IMMEDIATE literals into it,
// unless a walk bound cut it.
func withLiterals(ctx context.Context, f *facts, pending []literal) (*facts, error) {
	if f.cut == CutNone && len(pending) > 0 {
		units, err := spliceLiterals(ctx, f, pending)
		if err != nil {
			return nil, err
		}

		f.units = units
	}

	return f, nil
}

// run parses sql and walks its top-level statements; false when it does
// not parse.
func (w *walker) run(sql string) bool {
	err := sqlorder.ParseScript(sql, func(stmts []node) {
		for _, st := range stmts {
			if !w.visit() {
				break
			}

			w.stmt(st)
		}
	})

	return err == nil
}

// spliceLiterals parses each pending literal and returns f's units with
// each parsed literal's statements in place of its EXECUTE IMMEDIATE box.
// A literal that does not parse leaves the box as a dynamic box. The
// literal walks share f's frames and walk bounds.
func spliceLiterals(ctx context.Context, f *facts, pending []literal) ([]unit, error) {
	repl := make(map[int][]unit, len(pending))

	for _, lit := range pending {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		var got []unit

		lw := &walker{
			sql: lit.sql, f: f, visited: f.walked, frame: lit.frame, fdepth: lit.fdepth,
			lit: 1, litMap: mapLiteral(lit.src, lit.sql, lit.srcStart), litSeq: lit.seq,
		}
		lw.keep = func(u unit) {
			u.dynamic, u.seq = true, lit.seq
			got = append(got, u)
		}

		f.parses++
		ok := lw.run(lit.sql)
		f.walked = lw.visited

		if lw.stop != CutNone {
			f.cut = lw.stop

			return f.units, nil
		}

		if !ok {
			continue
		}

		if box := f.units[lit.placeholder]; len(box.reads) > 0 {
			box.unknown = false // keep its USING reads in a plain box
			got = append([]unit{box}, got...)
		}

		repl[lit.placeholder] = got
	}

	out := make([]unit, 0, len(f.units))

	for i, u := range f.units {
		if r, ok := repl[i]; ok {
			out = append(out, r...)
		} else {
			out = append(out, u)
		}
	}

	return out, nil
}

// visit counts one syntax node; false once a walk bound is crossed.
func (w *walker) visit() bool {
	if w.stop != CutNone {
		return false
	}

	w.visited++
	if w.visited > MaxWalkNodes {
		w.stop = CutWalk

		return false
	}

	return true
}

// in enters one recursion level; false (and nothing to undo) once a walk
// bound is crossed.
func (w *walker) in() bool {
	if w.stop != CutNone {
		return false
	}

	if w.depth >= MaxWalkDepth {
		w.stop = CutDepth

		return false
	}

	w.depth++

	return true
}

func (w *walker) out() { w.depth-- }

// each calls fn for n's children, counting each as visited.
func (w *walker) each(n node, fn func(c node)) {
	k, err := n.NumChildren()
	if err != nil {
		return
	}

	for i := range k {
		c, err := n.Child(i)
		if err != nil || c == nil {
			continue
		}

		if !w.visit() {
			return
		}

		fn(c)
	}
}

// kids lists n's children, counting each as visited.
func (w *walker) kids(n node) []node {
	var out []node

	w.each(n, func(c node) { out = append(out, c) })

	return out
}

// text is n's source text.
func (w *walker) text(n node) string {
	s, e := sqlorder.Span(n)
	s = max(0, min(s, len(w.sql)))
	e = max(s, min(e, len(w.sql)))

	return w.sql[s:e]
}

// unitSeq is the number the current statement's units take: its own,
// or inside a literal, its EXECUTE IMMEDIATE's.
func (w *walker) unitSeq() int32 {
	if w.lit > 0 {
		return w.litSeq
	}

	return w.seq
}

// at maps a byte offset in the walked text to the statement text: inside
// a literal, through the literal's offset map.
func (w *walker) at(off int) int32 {
	if w.lit > 0 {
		return w.litMap.at(off)
	}

	return i32(off - w.base)
}

// offset is where n starts in the statement text.
func (w *walker) offset(n node) int32 { return w.at(sqlorder.Start(n)) }

// keyword is where the keyword kw starts in n's text (after a label,
// say), or n's start when it is not found.
func (w *walker) keyword(n node, kw string) int32 {
	s, e := sqlorder.Span(n)
	s, e = max(0, min(s, len(w.sql))), max(0, min(e, len(w.sql)))

	if i := codeIndexFold(w.sql[s:max(s, e)], kw); i >= 0 {
		return w.at(s + i)
	}

	return w.at(s)
}

// keywordAfter is where the first keyword kw starts between the end of
// prev and the start of n (ELSE after the previous branch), outside
// comments; n's start when there is none.
func (w *walker) keywordAfter(prev, n node, kw string) int32 {
	lo := sqlorder.End(prev)
	hi := sqlorder.Start(n)
	lo, hi = max(0, min(lo, len(w.sql))), max(0, min(hi, len(w.sql)))

	if i := codeIndexFold(w.sql[lo:max(lo, hi)], kw); i >= 0 {
		return w.at(lo + i)
	}

	return w.at(hi)
}

// codeIndexFold is the first whole-word index of the upper-case keyword
// kw in s outside "--", "#" and "/* */" comments, string literals and
// backquoted names, or -1.
func codeIndexFold(s, kw string) int {
	return codeIndex(s, func(i int) bool {
		return indexFold(s[i:min(len(s), i+len(kw)+1)], kw, false) == 0 && (i == 0 || !identByte(s[i-1])) &&
			(i+len(kw) == len(s) || !identByte(s[i+len(kw)]))
	})
}

// codeIndex is the first index i of s outside comments, string literals
// and backquoted names where at(i) holds, or -1.
func codeIndex(s string, at func(i int) bool) int {
	for i := 0; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], "--") || s[i] == '#':
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				return -1
			}

			i += j + 1
		case strings.HasPrefix(s[i:], "/*"):
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return -1
			}

			i += j + 4
		case s[i] == '\'' || s[i] == '"':
			i = skipString(s, i)
		case s[i] == '`':
			i = skipBacktick(s, i)
		default:
			if at(i) {
				return i
			}

			i++
		}
	}

	return -1
}

// codeText is s without its comments, its blanks collapsed to single
// spaces and trimmed.
func codeText(s string) string {
	var b strings.Builder

	for i := 0; i < len(s); {
		j := skipSpace(s, i)
		if j > i {
			b.WriteByte(' ')

			i = j

			continue
		}

		k := i + 1

		switch s[i] {
		case '\'', '"':
			k = skipString(s, i)
		case '`':
			k = skipBacktick(s, i)
		}

		b.WriteString(s[i:k])
		i = k
	}

	return strings.TrimSpace(b.String())
}

// stmts walks a statement list.
func (w *walker) stmts(list node) {
	w.each(list, w.stmt)
}

// stmt walks one statement.
func (w *walker) stmt(n node) {
	if !w.in() {
		return
	}
	defer w.out()

	if h, ok := n.(*googlesql.ASTHintedStatement); ok {
		w.each(h, func(c node) {
			if _, hint := c.(*googlesql.ASTHint); !hint {
				w.stmt(c)
			}
		})

		return
	}

	w.seq++

	switch s := n.(type) {
	case *googlesql.ASTIfStatement:
		w.ifStmt(s)
	case *googlesql.ASTCaseStatement:
		w.caseStmt(s)
	case *googlesql.ASTWhileStatement:
		w.whileStmt(s)
	case *googlesql.ASTRepeatStatement:
		w.repeatStmt(s)
	case *googlesql.ASTForInStatement:
		w.forStmt(s)
	case *googlesql.ASTBeginEndBlock:
		w.block(s)
	case *googlesql.ASTCreateFunctionStatement, *googlesql.ASTCreateTableFunctionStatement,
		*googlesql.ASTCreateProcedureStatement:
		// Definitions: their bodies run elsewhere, if ever.
	default:
		w.simple(n)
	}
}

// shape is how a statement kind becomes a unit.
type shape struct {
	op     Op
	words  string // the label's first words
	target bool   // the first path is the written name
	named  bool   // the first path joins the label (CREATE MODEL, CALL)
	query  bool   // has a result
	ranged bool   // the target is a range variable (UPDATE, DELETE, MERGE)
}

// shapeOf classifies a statement that is not control flow.
func shapeOf(n node) shape {
	switch s := n.(type) {
	case *googlesql.ASTQueryStatement:
		return shape{op: OpSelect, words: "SELECT", query: true}
	case *googlesql.ASTCreateTableStatement:
		if temp, _ := s.IsTemp(); temp {
			return shape{op: OpCreateTemp, words: "CREATE TEMP", target: true}
		}

		return shape{op: OpCreateTable, words: "CREATE TABLE", target: true}
	case *googlesql.ASTCreateViewStatement:
		return shape{op: OpCreateView, words: "CREATE VIEW", target: true}
	case *googlesql.ASTCreateMaterializedViewStatement:
		return shape{op: OpCreateView, words: "CREATE MATERIALIZED VIEW", target: true}
	case *googlesql.ASTCreateApproxViewStatement:
		return shape{op: OpCreateView, words: "CREATE APPROX VIEW", target: true}
	case *googlesql.ASTCreateSnapshotTableStatement:
		return shape{op: OpCreateTable, words: "CREATE SNAPSHOT TABLE", target: true}
	case *googlesql.ASTCreateExternalTableStatement:
		return shape{op: OpCreateTable, words: "CREATE EXTERNAL TABLE", target: true}
	case *googlesql.ASTCreateModelStatement:
		return shape{op: OpCreateModel, words: "CREATE MODEL", named: true}
	case *googlesql.ASTInsertStatement:
		return shape{op: OpInsert, words: "INSERT INTO", target: true}
	case *googlesql.ASTMergeStatement:
		return shape{op: OpMerge, words: "MERGE", target: true, ranged: true}
	case *googlesql.ASTUpdateStatement:
		return shape{op: OpUpdate, words: "UPDATE", target: true, ranged: true}
	case *googlesql.ASTDeleteStatement:
		return shape{op: OpDelete, words: "DELETE", target: true, ranged: true}
	case *googlesql.ASTTruncateStatement:
		return shape{op: OpTruncate, words: "TRUNCATE", target: true}
	case *googlesql.ASTAuxLoadDataStatement:
		return shape{op: OpLoad, words: "LOAD DATA", target: true}
	case *googlesql.ASTExportDataStatement:
		return shape{op: OpExport, words: "EXPORT DATA"}
	case *googlesql.ASTVariableDeclaration:
		return shape{op: OpDeclare, words: "DECLARE"}
	case *googlesql.ASTSingleAssignment, *googlesql.ASTAssignmentFromStruct,
		*googlesql.ASTSystemVariableAssignment:
		return shape{op: OpSet, words: "SET"}
	case *googlesql.ASTAssertStatement:
		return shape{op: OpAssert, words: "ASSERT"}
	case *googlesql.ASTCallStatement:
		return shape{op: OpCall, words: "CALL", named: true}
	case *googlesql.ASTExecuteImmediateStatement:
		return shape{op: OpExecute, words: "EXECUTE IMMEDIATE"}
	default:
		return shape{op: OpOther}
	}
}

// simple walks a statement that is not control flow into one unit.
func (w *walker) simple(n node) {
	sh := shapeOf(n)
	u := unit{op: sh.op, seq: w.seq, frame: w.frame, offset: w.offset(n), query: sh.query}
	bs := &sink{self: -1}
	sc := &scope{}

	prevU, prevS := w.u, w.sk
	w.u, w.sk = &u, bs

	defer func() { w.u, w.sk = prevU, prevS }()

	u.inPlace = sh.op == OpInsert || sh.op == OpUpdate || sh.op == OpMerge || sh.op == OpDelete

	switch s := n.(type) {
	case *googlesql.ASTDropStatement:
		if w.dropTemp(s) {
			return
		}
	case *googlesql.ASTAuxLoadDataStatement:
		u.tempWrite, _ = s.IsTempTable()
		mode, _ := s.InsertionMode()
		u.inPlace = mode != googlesql.ASTAuxLoadDataStatementEnums_InsertionModeOverwrite
	case *googlesql.ASTCreateTableStatement:
		u.tempWrite = sh.op == OpCreateTemp
	case *googlesql.ASTCallStatement:
		u.unknown = true
	case *googlesql.ASTExecuteImmediateStatement:
		sql, src, srcStart, ok := w.execute(s, &u, sc)
		u.uses = w.usesOf(s)
		w.finish(&u, bs, sh, "")

		// Past MaxLiterals, a literal stays a dynamic box unparsed.
		if ok && len(w.pending) < MaxLiterals {
			w.pending = append(w.pending, literal{
				placeholder: w.kept - 1, sql: sql, src: src, srcStart: srcStart, frame: w.frame, fdepth: w.fdepth, seq: u.seq,
			})
		}

		return
	}

	if w.assign(n, &u, sc) {
		w.finish(&u, bs, sh, w.labelTail(n, sh, ""))

		return
	}

	var name string

	first := true

	w.each(n, func(c node) {
		if p, ok := c.(*googlesql.ASTPathExpression); ok && first && (sh.target || sh.named) {
			first = false
			name = w.pathTarget(p, &u, sh, sc)

			return
		}

		w.stmtChild(c, &u, sc)
	})

	u.uses = w.usesOf(n)
	w.finish(&u, bs, sh, w.labelTail(n, sh, name))
}

func (w *walker) dropTemp(s *googlesql.ASTDropStatement) bool {
	k, err := s.SchemaObjectKind()
	if err != nil || k != googlesql.SchemaObjectKindKTable {
		return false
	}

	p, err := s.Name()
	if err != nil || p == nil {
		return false
	}

	vec, err := p.ToIdentifierVector()
	if err != nil || len(vec) == 0 {
		return false
	}

	r := makeRef(vec, 0)
	if !r.session && r.qualified {
		return false
	}

	w.keepUnit(unit{frame: w.frame, drop: r.name})

	return true
}

// pathTarget records a statement's first path: the written name, or the
// name its label shows. It returns the name as written.
func (w *walker) pathTarget(p *googlesql.ASTPathExpression, u *unit, sh shape, sc *scope) string {
	vec, err := p.ToIdentifierVector()
	if err != nil || len(vec) == 0 {
		return ""
	}

	r := makeRef(vec, w.offset(p))
	if sh.target {
		u.target = r
	}

	if sh.ranged {
		sc.addRange(implicitAlias(vec))
	}

	return strings.Join(vec, ".")
}

// stmtChild walks one child of a statement that is not its target.
func (w *walker) stmtChild(c node, u *unit, sc *scope) {
	switch x := c.(type) {
	case *googlesql.ASTQuery:
		w.queryTop(x, sc, u.op == OpSelect)
	case *googlesql.ASTAlias:
		sc.addRange(aliasName(x))
	case *googlesql.ASTFromClause:
		w.from(x, sc)
	case *googlesql.ASTTablePathExpression, *googlesql.ASTTableSubquery, *googlesql.ASTJoin,
		*googlesql.ASTParenthesizedJoin, *googlesql.ASTTVF, *googlesql.ASTGraphTableQuery:
		w.tableExpr(c, sc)
	case *googlesql.ASTCloneDataSource, *googlesql.ASTCopyDataSource:
		w.each(x, func(p node) {
			if pe, ok := p.(*googlesql.ASTPathExpression); ok {
				w.resolvePath(pe, sc)
			} else {
				w.qnode(p, sc)
			}
		})
	case *googlesql.ASTPathExpression:
		// A second path (CREATE TABLE … LIKE): schema only, not a read.
	default:
		w.qnode(c, sc)
	}
}

// labelTail is what follows the label's first words.
func (w *walker) labelTail(n node, sh shape, name string) string {
	switch sh.op {
	case OpDeclare:
		for _, c := range w.kids(n) {
			if _, ok := c.(*googlesql.ASTIdentifierList); ok {
				return w.text(c)
			}
		}

		return ""
	case OpSet:
		t := w.text(n)
		if i := codeIndex(t, func(i int) bool { return t[i] == '=' }); i > 3 {
			return codeText(t[3:i])
		}

		return ""
	case OpOther:
		return firstWords(w.text(n), 2)
	default:
		return name
	}
}

// finish completes u's reads, label and variable-use spans (its CTEs'
// queries are theirs) and keeps it when the linker must see it.
func (w *walker) finish(u *unit, bs *sink, sh shape, tail string) {
	u.reads, u.finalDeps = bs.reads, bs.deps

	if len(u.ctes) > 0 && len(u.uses) > 0 {
		cuts := make([]span, 0, len(u.ctes))
		for i := range u.ctes {
			cuts = append(cuts, u.ctes[i].uses...)
		}

		u.uses = minus(u.uses, cuts)
	}

	label := sh.words
	if u.op != sh.op {
		label = opWords(u.op) // a pipe sink changed the kind
	}

	switch {
	case sh.op == OpOther:
		label = tail
	case u.target.name != "":
		label += " " + u.target.name
	case tail != "":
		label += " " + tail
	}

	u.label = cutText(fold(label))

	if u.kept() {
		w.keepUnit(*u)
	}
}

// keepUnit counts stored units for literal placeholder indexes.
func (w *walker) keepUnit(u unit) {
	w.keep(u)
	w.kept++
}

// opWords are the label's first words of a kind a pipe sink sets.
func opWords(op Op) string {
	switch op {
	case OpInsert:
		return "INSERT INTO"
	case OpExport:
		return "EXPORT DATA"
	case OpCreateTemp:
		return "CREATE TEMP"
	case OpCreateTable:
		return "CREATE TABLE"
	default:
		return ""
	}
}

// drawWords are the words without which a statement draws nothing.
var drawWords = [...]string{
	"SELECT", "FROM", "INSERT", "MERGE", "UPDATE", "DELETE", "CREATE", "TRUNCATE", "LOAD", "EXPORT",
	"EXECUTE", "CALL", "ASSERT", "TABLE", "IF", "CASE", "WHILE", "LOOP", "REPEAT", "FOR", "BEGIN",
}

// mayDraw reports a statement worth parsing: its text mentions one of
// drawWords in any case. One that does not (SET i = 0) draws nothing and
// holds exactly one statement.
func mayDraw(text string) bool {
	for _, kw := range drawWords {
		if containsFold(text, kw) {
			return true
		}
	}

	return false
}

// firstWords is s's first n words.
func firstWords(s string, n int) string {
	f := strings.Fields(s[:min(len(s), 200)])

	return strings.Join(f[:min(n, len(f))], " ")
}
