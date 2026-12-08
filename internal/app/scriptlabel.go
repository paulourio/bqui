package app

import (
	"strings"
	"unicode"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"
)

// Bounds for scanning SQL into job tree labels.
const (
	// exprLookbackBytes bounds how far before an expression's position
	// exprWithContext scans the parent script for its enclosing clause.
	exprLookbackBytes = 512
	// actionScanBytes bounds how much of a statement semanticLabel inspects
	// when extracting a DDL/DML target from SQL text.
	actionScanBytes = 2048
	// maxActionTokens bounds the SQL tokens read for a statement header.
	maxActionTokens = 16
)

// collapseSQL returns a single-line SQL preview of at most n bytes
// (appending "…" when cut), collapsing whitespace across lines, stripping
// comments outside quotes and tightening spaces next to parentheses. If
// sql holds only comments, it collapses the raw text instead.
func collapseSQL(sql string, n int) string {
	if n <= 0 || sql == "" {
		return ""
	}

	if len(sql) > MaxStatementTextBytes {
		sql = sql[:runeCut(sql, MaxStatementTextBytes)]
	}

	if out := collapseSQLText(sql, n, true); out != "" {
		return out
	}

	return collapseSQLText(sql, n, false)
}

// sqlCollapser builds a bounded single-line SQL snippet.
type sqlCollapser struct {
	out       strings.Builder
	limit     int
	space     bool // emit one space before the next token
	afterOpen bool // previous emitted byte was '('
	cut       bool
}

func (c *sqlCollapser) emit(r rune) bool {
	need := utf8.RuneLen(r)
	emitSpace := c.space && c.out.Len() > 0 && !c.afterOpen && r != ')'

	if emitSpace {
		need++
	}

	if c.out.Len()+need > c.limit {
		c.cut = true

		return false
	}

	if emitSpace {
		c.out.WriteByte(' ')
	}

	c.out.WriteRune(r)
	c.space = false
	c.afterOpen = r == '('

	return true
}

func (c *sqlCollapser) emitRaw(r rune) bool {
	need := utf8.RuneLen(r)
	if c.out.Len()+need > c.limit {
		c.cut = true

		return false
	}

	c.out.WriteRune(r)
	c.space = false
	c.afterOpen = false

	return true
}

func collapseSQLText(sql string, n int, stripComments bool) string {
	c := sqlCollapser{limit: n}

	for i := 0; i < len(sql) && !c.cut; {
		if stripComments {
			if next, ok := skipSQLComment(sql, i); ok {
				c.space = true
				i = next

				continue
			}
		}

		if next, ok := c.copyQuoted(sql, i); ok {
			i = next

			continue
		}

		r, w := utf8.DecodeRuneInString(sql[i:])
		i += w

		if unicode.IsSpace(r) {
			c.space = true

			continue
		}

		c.emit(r)
	}

	if c.cut {
		c.out.WriteString("…")
	}

	return c.out.String()
}

// copyQuoted copies a single-, double-, triple- or backtick-quoted SQL
// literal/identifier starting at sql[i], collapsing internal line breaks
// into spaces so the preview stays single-line.
func (c *sqlCollapser) copyQuoted(sql string, i int) (int, bool) {
	q := sql[i]
	if q != '\'' && q != '"' && q != '`' {
		return i, false
	}

	delimLen := 1
	if q != '`' && i+2 < len(sql) && sql[i+1] == q && sql[i+2] == q {
		delimLen = 3
	}

	if !c.emit(rune(q)) {
		return len(sql), true
	}

	for k := 1; k < delimLen; k++ {
		if !c.emitRaw(rune(q)) {
			return len(sql), true
		}
	}

	i += delimLen

	return c.copyQuotedBody(sql, i, q, delimLen), true
}

func (c *sqlCollapser) copyQuotedBody(sql string, i int, q byte, delimLen int) int {
	for i < len(sql) && !c.cut {
		if sql[i] == '\\' && i+1 < len(sql) {
			r, w := utf8.DecodeRuneInString(sql[i+1:])
			if !c.emitRaw('\\') || !c.emitRaw(flatQuoteRune(r)) {
				return len(sql)
			}

			i += 1 + w

			continue
		}

		if hasQuoteEnd(sql, i, q, delimLen) {
			for range delimLen {
				if !c.emitRaw(rune(q)) {
					return len(sql)
				}
			}

			return i + delimLen
		}

		r, w := utf8.DecodeRuneInString(sql[i:])
		i += w

		if !c.emitRaw(flatQuoteRune(r)) {
			return len(sql)
		}
	}

	return i
}

func hasQuoteEnd(sql string, i int, q byte, delimLen int) bool {
	if delimLen == 1 {
		return sql[i] == q
	}

	return i+2 < len(sql) && sql[i] == q && sql[i+1] == q && sql[i+2] == q
}

func flatQuoteRune(r rune) rune {
	if r == '\n' || r == '\r' || r == '\t' {
		return ' '
	}

	return r
}

// skipSQLComment advances past a --, # or /* ... */ comment at sql[i].
func skipSQLComment(sql string, i int) (int, bool) {
	switch {
	case sql[i] == '#':
		return skipLineComment(sql, i+1), true
	case sql[i] == '-' && i+1 < len(sql) && sql[i+1] == '-':
		return skipLineComment(sql, i+2), true
	case sql[i] == '/' && i+1 < len(sql) && sql[i+1] == '*':
		if end := strings.Index(sql[i+2:], "*/"); end >= 0 {
			return i + 2 + end + 2, true
		}

		return len(sql), true
	}

	return i, false
}

func skipLineComment(sql string, i int) int {
	if nl := strings.IndexByte(sql[i:], '\n'); nl >= 0 {
		return i + nl + 1
	}

	return len(sql)
}

// statementTarget reads a statement's bare target object name from
// jobs.list's query statistics, and whether it is a temporary object in
// a hidden script/session dataset.
func statementTarget(q *bigquery.JobStatistics2) (name string, temp bool) {
	if q == nil {
		return "", false
	}

	switch {
	case q.DdlDestinationTable != nil:
		return q.DdlDestinationTable.TableId, strings.HasPrefix(q.DdlDestinationTable.DatasetId, "_")
	case q.DdlTargetTable != nil:
		return q.DdlTargetTable.TableId, strings.HasPrefix(q.DdlTargetTable.DatasetId, "_")
	case q.DdlTargetRoutine != nil:
		return q.DdlTargetRoutine.RoutineId, strings.HasPrefix(q.DdlTargetRoutine.DatasetId, "_")
	case q.DdlTargetDataset != nil:
		return q.DdlTargetDataset.DatasetId, false
	case q.DdlTargetRowAccessPolicy != nil:
		return q.DdlTargetRowAccessPolicy.PolicyId, false
	case q.DclTargetTable != nil:
		return q.DclTargetTable.TableId, strings.HasPrefix(q.DclTargetTable.DatasetId, "_")
	case q.DclTargetView != nil:
		return q.DclTargetView.TableId, strings.HasPrefix(q.DclTargetView.DatasetId, "_")
	case q.DclTargetDataset != nil:
		return q.DclTargetDataset.DatasetId, false
	}

	return "", false
}

// parentSQL is the script SQL held on a parent job, or "".
func parentSQL(parent *bigquery.Job) string {
	if parent == nil || parent.Configuration == nil || parent.Configuration.Query == nil {
		return ""
	}

	return parent.Configuration.Query.Query
}

// treeDesc is the statement's concise description in the job tree:
// enclosing script context for expressions, compact verb + bare target
// for DDL/DML/LOAD/DCL, and collapsed SQL for queries and everything else.
func treeDesc(st Statement, scriptSQL string) string {
	if st.Expression {
		return exprDesc(st, scriptSQL)
	}

	if s := semanticLabel(st); s != "" {
		return clipLabel(s, statementLabelBytes)
	}

	return st.FirstLine(statementLabelBytes)
}

// exprDesc is an expression child job's description: its enclosing script
// clause (SET x = …, IF …, FOR r IN …) when found in scriptSQL, else its
// collapsed SQL.
func exprDesc(st Statement, scriptSQL string) string {
	expr := st.FirstLine(statementLabelBytes)
	if st.Procedure == "" && scriptSQL != "" && st.Pos.Line > 0 {
		if withCtx, ok := exprWithContext(scriptSQL, st.Pos, st.Text, expr); ok {
			return clipLabel(withCtx, statementLabelBytes)
		}
	}

	return expr
}

// rowToolTip is a statement's base tooltip text: the enclosing context for
// an expression, or collapsed literal SQL otherwise (so hovering a compact
// DDL/DML label shows the full table path and statement).
func rowToolTip(st Statement, scriptSQL string) string {
	if st.Expression {
		return exprDesc(st, scriptSQL)
	}

	return st.FirstLine(statementLabelBytes)
}

func clipLabel(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return strings.TrimRight(s[:runeCut(s, n)], " ") + "…"
}

// semanticLabel builds a concise "VERB [NOUN] target" label from BigQuery
// metadata when present, else from the statement's SQL header.
func semanticLabel(st Statement) string {
	if st.Target != "" && st.Kind != "" {
		if s := metaLabel(st.Kind, st.Target, st.TargetTemp); s != "" {
			return s
		}
	}

	return sqlActionLabel(st.Text)
}

// metaLabel formats a statement from BigQuery's statementType and target.
func metaLabel(kind, target string, temp bool) string {
	verb, rest, ok := splitKindVerb(kind)
	if !ok {
		return ""
	}

	noun := shortKindNoun(rest)

	return formatAction(verb, temp, noun, target)
}

func splitKindVerb(kind string) (verb, rest string, ok bool) {
	for _, v := range []string{"CREATE", "DROP", "ALTER", "UNDROP", "GRANT", "REVOKE"} {
		if after, found := strings.CutPrefix(kind, v+"_"); found {
			return v, after, true
		}
	}

	return "", "", false
}

// shortKindNoun maps the object suffix of a BigQuery statementType to its
// concise tree noun ("" for plain tables, so CREATE_TABLE → "CREATE foo").
func shortKindNoun(rest string) string {
	switch rest {
	case "TABLE", "TABLE_AS_SELECT", "TABLE_CLONE", "TABLE_COPY", "ON_TABLE":
		return ""
	case "VIEW", "ON_VIEW":
		return "VIEW"
	case "MATERIALIZED_VIEW":
		return "MV"
	case "SNAPSHOT_TABLE":
		return "SNAPSHOT"
	case "EXTERNAL_TABLE":
		return "EXTERNAL"
	case "SCHEMA", "EXTERNAL_SCHEMA", "ON_SCHEMA":
		return "SCHEMA"
	case "FUNCTION", "TABLE_FUNCTION":
		return "FN"
	case "PROCEDURE":
		return "PROC"
	case "MODEL":
		return "MODEL"
	case "INDEX", "SEARCH_INDEX", "VECTOR_INDEX":
		return "INDEX"
	case "ROW_ACCESS_POLICY":
		return "POLICY"
	}

	return ""
}

func formatAction(verb string, temp bool, noun, target string) string {
	var b strings.Builder

	b.WriteString(verb)

	if temp && verb == "CREATE" {
		b.WriteString(" TEMP")
	}

	if noun != "" {
		b.WriteByte(' ')
		b.WriteString(noun)
	}

	b.WriteByte(' ')
	b.WriteString(target)

	return b.String()
}

// sqlActionLabel extracts a concise "VERB [TEMP] [NOUN] target" label
// from the opening tokens of a DDL, DML, LOAD DATA or CALL statement.
func sqlActionLabel(sql string) string {
	if len(sql) > actionScanBytes {
		sql = sql[:runeCut(sql, actionScanBytes)]
	}

	toks, _ := scanSQLTokens(sql, maxActionTokens)
	if len(toks) < 2 {
		return ""
	}

	switch strings.ToUpper(toks[0]) {
	case "CREATE":
		return parseCreateLabel(toks[1:])
	case "DROP":
		return parseDropLabel(toks[1:])
	case "ALTER":
		return parseAlterLabel(toks[1:])
	case "UNDROP":
		return parseUndropLabel(toks[1:])
	case "TRUNCATE":
		return parseSimpleTarget("TRUNCATE", toks[1:], "TABLE")
	case "INSERT":
		return parseSimpleTarget("INSERT", toks[1:], "INTO")
	case "MERGE":
		return parseSimpleTarget("MERGE", toks[1:], "INTO")
	case "UPDATE":
		return parseSimpleTarget("UPDATE", toks[1:], "")
	case "DELETE":
		return parseSimpleTarget("DELETE", toks[1:], "FROM")
	case "LOAD":
		return parseLoadLabel(toks[1:])
	case "CALL":
		return parseSimpleTarget("CALL", toks[1:], "")
	}

	return ""
}

func parseCreateLabel(toks []string) string {
	i := 0
	if matchWords(toks, i, "OR", "REPLACE") {
		i += 2
	}

	temp := false
	if i < len(toks) && (isWord(toks[i], "TEMP") || isWord(toks[i], "TEMPORARY")) {
		temp = true
		i++
	}

	noun, next, ok := matchDDLObject(toks, i)
	if !ok {
		return ""
	}

	i = next
	if matchWords(toks, i, "IF", "NOT", "EXISTS") {
		i += 3
	}

	target := readObjectTarget(toks, i)
	if target == "" {
		return ""
	}

	return formatAction("CREATE", temp, noun, target)
}

func parseDropLabel(toks []string) string {
	i := 0
	if i < len(toks) && (isWord(toks[i], "TEMP") || isWord(toks[i], "TEMPORARY")) {
		i++
	}

	noun, next, ok := matchDDLObject(toks, i)
	if !ok {
		return ""
	}

	i = next
	if matchWords(toks, i, "IF", "EXISTS") {
		i += 2
	}

	target := readObjectTarget(toks, i)
	if target == "" {
		return ""
	}

	return formatAction("DROP", false, noun, target)
}

func parseAlterLabel(toks []string) string {
	noun, i, ok := matchDDLObject(toks, 0)
	if !ok {
		return ""
	}

	if matchWords(toks, i, "IF", "EXISTS") {
		i += 2
	}

	target := readObjectTarget(toks, i)
	if target == "" {
		return ""
	}

	return formatAction("ALTER", false, noun, target)
}

func parseUndropLabel(toks []string) string {
	if !matchWords(toks, 0, "SCHEMA") {
		return ""
	}

	i := 1
	if matchWords(toks, i, "IF", "NOT", "EXISTS") {
		i += 3
	}

	target := readObjectTarget(toks, i)
	if target == "" {
		return ""
	}

	return formatAction("UNDROP", false, "SCHEMA", target)
}

func parseLoadLabel(toks []string) string {
	if !matchWords(toks, 0, "DATA") {
		return ""
	}

	i := 1
	if i < len(toks) && (isWord(toks[i], "INTO") || isWord(toks[i], "OVERWRITE")) {
		i++
	}

	target := readObjectTarget(toks, i)
	if target == "" {
		return ""
	}

	return "LOAD " + target
}

func parseSimpleTarget(verb string, toks []string, optWord string) string {
	i := 0
	if optWord != "" && i < len(toks) && isWord(toks[i], optWord) {
		i++
	}

	target := readObjectTarget(toks, i)
	if target == "" {
		return ""
	}

	return verb + " " + target
}

// matchDDLObject matches the DDL object keyword(s) at toks[i] and returns
// its concise noun ("" for TABLE) and next index.
func matchDDLObject(toks []string, i int) (noun string, next int, ok bool) {
	switch {
	case matchWords(toks, i, "MATERIALIZED", "VIEW"):
		return "MV", i + 2, true
	case matchWords(toks, i, "SNAPSHOT", "TABLE"):
		return "SNAPSHOT", i + 2, true
	case matchWords(toks, i, "EXTERNAL", "TABLE"):
		return "EXTERNAL", i + 2, true
	case matchWords(toks, i, "EXTERNAL", "SCHEMA"):
		return "SCHEMA", i + 2, true
	case matchWords(toks, i, "TABLE", "FUNCTION"):
		return "FN", i + 2, true
	case matchWords(toks, i, "SEARCH", "INDEX"), matchWords(toks, i, "VECTOR", "INDEX"):
		return "INDEX", i + 2, true
	case matchWords(toks, i, "ROW", "ACCESS", "POLICY"):
		return "POLICY", i + 3, true
	case matchWords(toks, i, "TABLE"):
		return "", i + 1, true
	case matchWords(toks, i, "VIEW"):
		return "VIEW", i + 1, true
	case matchWords(toks, i, "SCHEMA"):
		return "SCHEMA", i + 1, true
	case matchWords(toks, i, "FUNCTION"):
		return "FN", i + 1, true
	case matchWords(toks, i, "PROCEDURE"):
		return "PROC", i + 1, true
	case matchWords(toks, i, "MODEL"):
		return "MODEL", i + 1, true
	case matchWords(toks, i, "INDEX"):
		return "INDEX", i + 1, true
	}

	return "", i, false
}

// readObjectTarget reads a possibly dotted BigQuery identifier starting at
// toks[i] (such as `proj.ds.foo`, `proj`.`ds`.`foo`, my-proj.ds.foo or
// foo) and returns its bare final segment.
func readObjectTarget(toks []string, i int) string {
	if i >= len(toks) || !isIdentToken(toks[i]) {
		return ""
	}

	if next, ok := skipHyphenProject(toks, i); ok {
		i = next
	}

	last := toks[i]
	for i+2 < len(toks) && toks[i+1] == "." && isIdentToken(toks[i+2]) {
		i += 2
		last = toks[i]
	}

	return shortObjectName(last)
}

// skipHyphenProject advances past an unquoted hyphenated project ID (like
// my-proj-123) when a dot and dataset identifier immediately follow it.
func skipHyphenProject(toks []string, i int) (int, bool) {
	if toks[i][0] == '`' {
		return i, false
	}

	j := i
	seenHyphen := false

	for j+1 < len(toks) {
		switch {
		case toks[j+1] == "-":
			seenHyphen = true
			j++
		case seenHyphen && isProjectPart(toks[j+1]):
			j++
		case seenHyphen && toks[j+1] == "." && j+2 < len(toks) && isIdentToken(toks[j+2]):
			return j + 2, true
		default:
			return i, false
		}
	}

	return i, false
}

func isProjectPart(tok string) bool {
	if tok == "" || tok[0] == '`' {
		return false
	}

	r, _ := utf8.DecodeRuneInString(tok)

	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// shortObjectName returns the bare object name from a single or dotted
// SQL identifier, stripping backticks and any project.dataset prefix.
func shortObjectName(raw string) string {
	s := strings.Trim(raw, "`")
	if dot := strings.LastIndexByte(s, '.'); dot >= 0 {
		s = s[dot+1:]
	}

	s = strings.TrimSpace(strings.Trim(s, "`"))
	if s == "" || invalidTargetKeyword(s) {
		return ""
	}

	return s
}

func isIdentToken(tok string) bool {
	if tok == "" {
		return false
	}

	if tok[0] == '`' {
		return len(tok) > 2 && tok[len(tok)-1] == '`'
	}

	r, _ := utf8.DecodeRuneInString(tok)

	return unicode.IsLetter(r) || r == '_'
}

func invalidTargetKeyword(s string) bool {
	switch strings.ToUpper(s) {
	case "AS", "SELECT", "WITH", "SET", "WHERE", "VALUES", "FROM", "USING", "ON", "IF":
		return true
	}

	return false
}

func isWord(tok, want string) bool { return strings.EqualFold(tok, want) }

func matchWords(toks []string, i int, words ...string) bool {
	if i+len(words) > len(toks) {
		return false
	}

	for k, w := range words {
		if !strings.EqualFold(toks[i+k], w) {
			return false
		}
	}

	return true
}

// exprWithContext prepends the enclosing script clause (SET x =, DECLARE
// x =, IF, WHILE, FOR r IN, …) to an expression child job when pos matches
// stmtText in scriptSQL.
func exprWithContext(scriptSQL string, pos SQLPos, stmtText, collapsedExpr string) (string, bool) {
	off, ok := SQLPosOffset(scriptSQL, pos)
	if !ok || !exprMatchesAt(scriptSQL[off:], stmtText) {
		return "", false
	}

	winStart := max(0, off-exprLookbackBytes)
	win := scriptSQL[winStart:off]

	if winStart > 0 {
		win = trimCutWindow(win)
	}

	toks := scanWindowTokens(win)
	toks = trailingClauseTokens(toks)

	if len(toks) == 0 {
		return "", false
	}

	return formatExprClause(toks, collapsedExpr)
}

// trimCutWindow drops a partial leading line (which may start mid-word or
// mid-line-comment) and any closing "*/" of a block comment opened before
// the window.
func trimCutWindow(win string) string {
	for len(win) > 0 && !utf8.RuneStart(win[0]) {
		win = win[1:]
	}

	if nl := strings.IndexByte(win, '\n'); nl >= 0 && nl+1 < len(win) {
		win = win[nl+1:]
	}

	if closeIdx := strings.Index(win, "*/"); closeIdx >= 0 {
		openIdx := strings.Index(win, "/*")
		if openIdx < 0 || closeIdx < openIdx {
			win = win[closeIdx+2:]
		}
	}

	return win
}

// scanWindowTokens tokenizes win; if the window started inside a string
// literal (leaving an unmatched quote at the end), it retries once from
// after that quote so trailing clause tokens stay aligned.
func scanWindowTokens(win string) []string {
	toks, unclosed := scanSQLTokens(win, 0)
	if unclosed == 0 {
		return toks
	}

	if idx := strings.IndexByte(win, unclosed); idx >= 0 {
		toks, _ = scanSQLTokens(win[idx+1:], 0)
	}

	return toks
}

// exprMatchesAt checks that scriptAt starts with the opening non-blank
// bytes of stmtText (ignoring CRLF vs LF differences), so a stale or
// edited script never attaches a wrong enclosing clause.
func exprMatchesAt(scriptAt, stmtText string) bool {
	want := firstSnippet(stmtText, 16)
	if want == "" {
		return false
	}

	got := firstSnippet(scriptAt, len(want))

	return strings.HasPrefix(got, want)
}

// firstSnippet returns up to n bytes of s after trimming leading spaces
// and removing '\r' so CRLF scripts match LF frame text.
func firstSnippet(s string, n int) string {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	if s == "" {
		return ""
	}

	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < n; {
		r, w := utf8.DecodeRuneInString(s[i:])
		i += w

		if r == '\r' {
			continue
		}

		if b.Len()+w > n {
			break
		}

		b.WriteRune(r)
	}

	return b.String()
}

// trailingClauseTokens keeps only the tokens after the last statement or
// block delimiter in toks.
func trailingClauseTokens(toks []string) []string {
	start := 0

	for i, tok := range toks {
		if isClauseBoundary(tok) {
			start = i + 1
		}
	}

	return toks[start:]
}

func isClauseBoundary(tok string) bool {
	switch strings.ToUpper(tok) {
	case ";", "BEGIN", "THEN", "ELSE", "DO", "LOOP", "REPEAT", "TRY", "EXCEPTION":
		return true
	}

	return false
}

func formatExprClause(toks []string, expr string) (string, bool) {
	first := strings.ToUpper(toks[0])

	switch first {
	case "IF", "ELSEIF", "WHILE", "UNTIL", "WHEN", "CASE", "ASSERT":
		if len(toks) == 1 {
			return first + " " + expr, true
		}
	case "EXECUTE":
		if len(toks) == 2 && isWord(toks[1], "IMMEDIATE") {
			return "EXECUTE IMMEDIATE " + expr, true
		}
	case "RAISE":
		if len(toks) == 4 && matchWords(toks, 1, "USING", "MESSAGE", "=") {
			return "RAISE " + expr, true
		}
	case "SET":
		return formatSetClause(toks, expr)
	case "DECLARE":
		return formatDeclareClause(toks, expr)
	case "FOR":
		return formatForClause(toks, expr)
	}

	return "", false
}

func formatSetClause(toks []string, expr string) (string, bool) {
	if len(toks) < 3 || toks[len(toks)-1] != "=" {
		return "", false
	}

	target := joinCompactTargets(toks[1 : len(toks)-1])
	if target == "" {
		return "", false
	}

	return "SET " + target + " = " + expr, true
}

func formatDeclareClause(toks []string, expr string) (string, bool) {
	if len(toks) < 3 || !isWord(toks[len(toks)-1], "DEFAULT") || !isIdentToken(toks[1]) {
		return "", false
	}

	var b strings.Builder
	b.WriteString(strings.Trim(toks[1], "`"))

	for i := 2; i+1 < len(toks)-1 && toks[i] == "," && isIdentToken(toks[i+1]); i += 2 {
		b.WriteString(", ")
		b.WriteString(strings.Trim(toks[i+1], "`"))
	}

	return "DECLARE " + b.String() + " = " + expr, true
}

func formatForClause(toks []string, expr string) (string, bool) {
	if len(toks) < 3 || !isIdentToken(toks[1]) || !isWord(toks[2], "IN") {
		return "", false
	}

	v := strings.Trim(toks[1], "`")

	switch len(toks) {
	case 3:
		return "FOR " + v + " IN " + expr, true
	case 4:
		if toks[3] != "(" {
			return "", false
		}

		if strings.HasPrefix(expr, "(") {
			return "FOR " + v + " IN " + expr, true
		}

		if strings.HasSuffix(expr, "…") {
			return "FOR " + v + " IN (" + expr, true
		}

		return "FOR " + v + " IN (" + expr + ")", true
	}

	return "", false
}

// joinCompactTargets joins a SET target's tokens ("x" or "(a, b)").
func joinCompactTargets(toks []string) string {
	var b strings.Builder

	for i, tok := range toks {
		t := strings.Trim(tok, "`")
		if i > 0 && tok != "," && tok != ")" && toks[i-1] != "(" {
			b.WriteByte(' ')
		}

		b.WriteString(t)
	}

	return b.String()
}

// scanSQLTokens returns SQL words, backtick identifiers and single-byte
// punctuation from sql, skipping whitespace, comments and string literals.
// maxTokens == 0 returns all tokens; unclosed is the quote byte (' or ")
// when a string literal ran to the end of sql without closing.
func scanSQLTokens(sql string, maxTokens int) (toks []string, unclosed byte) {
	for i := 0; i < len(sql) && (maxTokens == 0 || len(toks) < maxTokens); {
		if next, ok := skipSQLComment(sql, i); ok {
			i = next

			continue
		}

		if next, ok, open := skipStringLiteral(sql, i); ok {
			if open != 0 {
				unclosed = open
			}

			i = next

			continue
		}

		if sql[i] == '`' {
			end := scanBacktick(sql, i)
			toks = append(toks, sql[i:end])
			i = end

			continue
		}

		r, w := utf8.DecodeRuneInString(sql[i:])
		if unicode.IsSpace(r) {
			i += w

			continue
		}

		if isWordStart(r) {
			end := scanWord(sql, i+w)
			toks = append(toks, sql[i:end])
			i = end

			continue
		}

		toks = append(toks, sql[i:i+w])
		i += w
	}

	return toks, unclosed
}

func skipStringLiteral(sql string, i int) (next int, ok bool, unclosed byte) {
	q := sql[i]
	if q != '\'' && q != '"' {
		return i, false, 0
	}

	delimLen := 1
	if i+2 < len(sql) && sql[i+1] == q && sql[i+2] == q {
		delimLen = 3
	}

	for i += delimLen; i < len(sql); {
		if sql[i] == '\\' && i+1 < len(sql) {
			i += 2

			continue
		}

		if hasQuoteEnd(sql, i, q, delimLen) {
			return i + delimLen, true, 0
		}

		i++
	}

	return len(sql), true, q
}

func scanBacktick(sql string, i int) int {
	for j := i + 1; j < len(sql); j++ {
		if sql[j] == '\\' && j+1 < len(sql) {
			j++

			continue
		}

		if sql[j] == '`' {
			return j + 1
		}
	}

	return len(sql)
}

func isWordStart(r rune) bool { return unicode.IsLetter(r) || r == '_' || r == '@' }

func scanWord(sql string, i int) int {
	for i < len(sql) {
		r, w := utf8.DecodeRuneInString(sql[i:])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$' && r != '@' {
			break
		}

		i += w
	}

	return i
}
