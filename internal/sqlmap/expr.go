package sqlmap

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// ExprKind says what a plan expression is.
type ExprKind uint8

// The kinds of plan expressions.
const (
	XOpaque ExprKind = iota // anything the grammar does not read: matches nothing
	XVar                    // $n
	XLit                    // 5, 'hamlet', NULL, DATE "2026-01-01"
	XCall                   // name(args … [ORDER BY …] [LIMIT n]) [OVER (…)]
	XTuple                  // { a, b }
)

// Expr is one parsed plan expression: the right side of a definition, a
// FILTER condition, a SORT key or a JOIN condition side.
type Expr struct {
	Kind     ExprKind
	Var      int    // XVar
	Lit      string // XLit, normalized as SQL literals are (numbers by value, strings unquoted)
	Name     string // XCall, upper case
	Distinct bool
	Args     []*Expr     // XCall arguments; XTuple elements
	Order    []OrderItem // XCall: ORDER BY inside the call
	Limit    string      // XCall: LIMIT inside the call
	Over     *Over       // XCall: an analytic call's window
}

// OrderItem is one ORDER BY key; X is nil for an empty key ("ORDER BY  ASC").
type OrderItem struct {
	X    *Expr
	Desc bool
}

// Over is an analytic call's window.
type Over struct {
	Part  []*Expr
	Order []OrderItem
}

var opaque = &Expr{Kind: XOpaque}

// ParseExpr parses one plan expression; text outside the grammar, or past
// MaxExprDepth or MaxExprNodes, is opaque.
func ParseExpr(s string) *Expr {
	p := newExprParser(s)
	x := p.expr()

	if p.failed || !p.done() {
		return opaque
	}

	return x
}

// ParseSort parses a SORT substep: keys with directions, and an optional
// trailing LIMIT.
func ParseSort(s string) (items []OrderItem, limit string, ok bool) {
	p := newExprParser(s)
	items = p.orderItems()
	limit = p.limitLit()

	if p.failed || !p.done() || len(items) == 0 {
		return nil, "", false
	}

	return items, limit, true
}

// ParseLimit parses a LIMIT substep ("LIMIT 10", "LIMIT 10 OFFSET 5").
func ParseLimit(s string) (string, bool) {
	p := newExprParser(s)
	lim := p.limitLit()

	if p.peekWord("OFFSET") {
		p.next()
		p.next()
	}

	if p.failed || !p.done() || lim == "" {
		return "", false
	}

	return lim, true
}

// Cond is one conjunct of a JOIN's ON: L = R, or a lone condition in L.
type Cond struct {
	L, R *Expr
}

// ParseJoin parses a JOIN substep such as
// "INNER HASH JOIN EACH  WITH ALL  ON $302 = $353": the words before
// JOIN and the ON conjuncts. "CROSS ALL  WITH ALL" is a cross join.
func ParseJoin(s string) (words []string, conds []Cond, ok bool) {
	p := newExprParser(s)

	for !p.done() && !p.peekWord("JOIN") {
		t := p.next()
		if t.kind != tIdent {
			return nil, nil, false
		}

		words = append(words, strings.ToUpper(t.text))
	}

	if !p.peekWord("JOIN") {
		// "CROSS ALL  WITH ALL": a cross join names no JOIN.
		return words, nil, len(words) > 0 && words[0] == "CROSS"
	}

	for !p.done() && !p.peekWord("ON") {
		p.next()
	}

	if p.done() {
		return words, nil, true
	}

	p.next()

	for {
		c := Cond{L: p.expr()}
		if p.peek().text == "=" {
			p.next()
			c.R = p.expr()
		}

		conds = append(conds, c)

		// Keys come as "ON $1 = $2 AND $3 = $4" or "ON $1 = $2, $3 = $4".
		if !p.peekWord("AND") && p.peek().text != "," {
			break
		}

		p.next()
	}

	if p.failed || !p.done() {
		return nil, nil, false
	}

	return words, conds, true
}

type tokKind uint8

const (
	tEOF tokKind = iota
	tVar
	tNum
	tStr
	tIdent
	tPunct
	tBad
)

type token struct {
	kind tokKind
	text string
}

type exprParser struct {
	toks   []token
	pos    int
	depth  int
	nodes  int
	failed bool
}

func newExprParser(s string) *exprParser {
	return &exprParser{toks: tokenize(s)}
}

func (p *exprParser) peek() token {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}

	return token{}
}

func (p *exprParser) next() token {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}

	return t
}

func (p *exprParser) done() bool { return p.pos >= len(p.toks) }

func (p *exprParser) peekWord(w string) bool {
	t := p.peek()

	return t.kind == tIdent && strings.EqualFold(t.text, w)
}

func (p *exprParser) expect(punct string) {
	if t := p.next(); t.kind != tPunct || t.text != punct {
		p.failed = true
	}
}

// expr parses one expression.
func (p *exprParser) expr() *Expr {
	p.depth++
	p.nodes++

	defer func() { p.depth-- }()

	if p.depth > MaxExprDepth || p.nodes > MaxExprNodes {
		p.failed = true
	}

	if p.failed {
		return opaque
	}

	t := p.next()

	switch t.kind {
	case tVar:
		v, err := strconv.Atoi(t.text[1:])
		if err != nil {
			p.failed = true
		}

		return &Expr{Kind: XVar, Var: v}
	case tNum:
		return &Expr{Kind: XLit, Lit: normNumber(t.text)}
	case tStr:
		return &Expr{Kind: XLit, Lit: t.text}
	case tIdent:
		return p.ident(t.text)
	default:
		if t.kind == tPunct && t.text == "{" {
			return p.tuple()
		}
	}

	p.failed = true

	return opaque
}

// ident parses what follows a name: a call, a typed literal, a keyword
// literal or an opaque type.
func (p *exprParser) ident(name string) *Expr {
	up := strings.ToUpper(name)

	switch {
	case up == "NULL" || up == "TRUE" || up == "FALSE":
		return &Expr{Kind: XLit, Lit: up}
	case p.peek().kind == tStr:
		return &Expr{Kind: XLit, Lit: p.next().text} // DATE "2026-01-01"
	case p.peek().text == "(":
		p.next()

		return p.call(up)
	case p.peek().text == "<":
		p.skipAngles()

		return opaque
	}

	p.failed = true

	return opaque
}

// skipAngles skips a balanced <…> type parameter list.
func (p *exprParser) skipAngles() {
	depth := 0

	for !p.done() {
		switch p.next().text {
		case "<":
			depth++
		case ">":
			depth--
			if depth == 0 {
				return
			}
		}
	}

	p.failed = true
}

func (p *exprParser) tuple() *Expr {
	x := &Expr{Kind: XTuple}

	if p.peek().text == "}" {
		p.next()

		return x
	}

	for !p.failed {
		x.Args = append(x.Args, p.expr())

		if p.peek().text != "," {
			break
		}

		p.next()
	}

	p.expect("}")

	return x
}

// call parses a call's arguments after "(".
func (p *exprParser) call(name string) *Expr {
	x := &Expr{Kind: XCall, Name: name}

	if p.peekWord("DISTINCT") {
		p.next()
		x.Distinct = true
	}

	for !p.failed && p.peek().text != ")" && !p.peekWord("ORDER") && !p.peekWord("LIMIT") {
		x.Args = append(x.Args, p.expr())

		if p.peek().text != "," {
			break
		}

		p.next()
	}

	if (name == "CAST" || name == "SAFE_CAST") && len(x.Args) == 1 && p.peekWord("AS") {
		p.skipCastType()
	}

	if p.peekWord("ORDER") {
		x.Order = p.orderItems()
	}

	x.Limit = p.limitLit()
	p.expect(")")

	if p.peekWord("OVER") {
		p.next()
		p.expect("(")
		x.Over = p.over()
		p.expect(")")
	}

	return x
}

// skipCastType consumes "AS <type> [FORMAT ...]" inside CAST(expr AS type)
// up to the closing ")" of the CAST call.
func (p *exprParser) skipCastType() {
	p.next() // AS

	depth := 0
	angles := 0
	sawType := false

	for !p.done() {
		t := p.peek()
		if depth == 0 && angles == 0 && t.text == ")" {
			if !sawType {
				p.failed = true
			}

			return
		}

		p.next()

		sawType = true

		switch t.text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
			if depth < 0 {
				p.failed = true

				return
			}
		case "<":
			angles++
		case ">":
			if angles > 0 {
				angles--
			}
		}
	}

	p.failed = true
}

func (p *exprParser) over() *Over {
	o := &Over{}

	if p.peekWord("PARTITION") {
		p.next()

		if !p.peekWord("BY") {
			p.failed = true

			return o
		}

		p.next()

		for !p.failed {
			o.Part = append(o.Part, p.expr())

			if p.peek().text != "," {
				break
			}

			p.next()
		}
	}

	if p.peekWord("ORDER") {
		o.Order = p.orderItems()
	}

	return o
}

// orderItems parses [ORDER BY] key [ASC|DESC] {, key [ASC|DESC]}; a key
// may be empty.
func (p *exprParser) orderItems() []OrderItem {
	if p.peekWord("ORDER") {
		p.next()

		if !p.peekWord("BY") {
			p.failed = true

			return nil
		}

		p.next()
	}

	var items []OrderItem

	for !p.failed {
		var it OrderItem

		if !p.peekWord("ASC") && !p.peekWord("DESC") {
			it.X = p.expr()
		}

		switch {
		case p.peekWord("DESC"):
			it.Desc = true

			p.next()
		case p.peekWord("ASC"):
			p.next()
		}

		items = append(items, it)

		if p.peek().text != "," {
			break
		}

		p.next()
	}

	return items
}

// limitLit parses an optional LIMIT n.
func (p *exprParser) limitLit() string {
	if !p.peekWord("LIMIT") {
		return ""
	}

	p.next()

	t := p.next()
	if t.kind != tNum {
		p.failed = true

		return ""
	}

	return normNumber(t.text)
}

// tokenize splits a substep into tokens. Strings come back unquoted, with
// backslash escapes applied. A character outside the grammar ends the
// list with a tBad token.
func tokenize(s string) []token {
	var out []token

	for i := 0; i < len(s); {
		if c := s[i]; c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++

			continue
		}

		t, j := scanToken(s, i, out)
		out = append(out, t)

		if t.kind == tBad {
			return out
		}

		i = j
	}

	return out
}

// scanToken reads the token at s[i] and returns it with the offset after
// it.
func scanToken(s string, i int, prev []token) (token, int) {
	c := s[i]

	switch {
	case c == '$':
		j := i + 1
		for j < len(s) && isDigit(s[j]) {
			j++
		}

		if j == i+1 || j-i-1 > 9 {
			return token{kind: tBad}, j
		}

		return token{tVar, s[i:j]}, j
	case isDigit(c) || (c == '-' && i+1 < len(s) && isDigit(s[i+1]) && !afterOperand(prev)):
		j := scanNumber(s, i)

		return token{tNum, s[i:j]}, j
	case c == '\'' || c == '"':
		str, j, ok := scanString(s, i)
		if !ok {
			return token{kind: tBad}, j
		}

		return token{tStr, str}, j
	case isIdentStart(c):
		j := i
		for j < len(s) && (isIdentStart(s[j]) || isDigit(s[j]) || s[j] == '.') {
			j++
		}

		return token{tIdent, s[i:j]}, j
	case c == ':' && i+1 < len(s) && s[i+1] == '=':
		return token{tPunct, ":="}, i + 2
	case strings.IndexByte("(){}[]<>,=", c) >= 0:
		return token{tPunct, s[i : i+1]}, i + 1
	}

	return token{kind: tBad}, i + 1
}

// afterOperand reports whether a '-' here would be a binary minus.
func afterOperand(out []token) bool {
	if len(out) == 0 {
		return false
	}

	t := out[len(out)-1]

	return t.kind == tVar || t.kind == tNum || t.kind == tStr || (t.kind == tPunct && (t.text == ")" || t.text == "}"))
}

func scanNumber(s string, i int) int {
	j := i + 1

	for j < len(s) {
		c := s[j]

		switch {
		case isDigit(c) || c == '.' || c == 'x' || c == 'X' || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'):
			j++
		case (c == '+' || c == '-') && (s[j-1] == 'e' || s[j-1] == 'E'):
			j++
		default:
			return j
		}
	}

	return j
}

// scanString reads a quoted string at s[i] and returns its content.
func scanString(s string, i int) (string, int, bool) {
	q := s[i]

	var b strings.Builder

	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			n, ok := writeEscape(&b, s[j:])
			if !ok {
				return "", min(j+2, len(s)), false
			}

			j += n - 1
		case q:
			return b.String(), j + 1, true
		default:
			b.WriteByte(s[j])
		}
	}

	return "", len(s), false
}

// writeEscape decodes one GoogleSQL backslash escape at the start of s and
// returns its byte length in s.
func writeEscape(b *strings.Builder, s string) (int, bool) {
	if len(s) < 2 {
		return 0, false
	}

	switch c := s[1]; c {
	case 'a':
		b.WriteByte('\a')
	case 'b':
		b.WriteByte('\b')
	case 'f':
		b.WriteByte('\f')
	case 'n':
		b.WriteByte('\n')
	case 'r':
		b.WriteByte('\r')
	case 't':
		b.WriteByte('\t')
	case 'v':
		b.WriteByte('\v')
	case '\\', '\'', '"', '`', '?':
		b.WriteByte(c)
	case 'x', 'X':
		if len(s) < 4 {
			return 0, false
		}

		v, err := strconv.ParseUint(s[2:4], 16, 8)
		if err != nil {
			return 0, false
		}

		b.WriteByte(byte(v))

		return 4, true
	case 'u', 'U':
		digits := 4
		if c == 'U' {
			digits = 8
		}

		if len(s) < 2+digits {
			return 0, false
		}

		v, err := strconv.ParseUint(s[2:2+digits], 16, 32)
		if err != nil || v > utf8.MaxRune || !utf8.ValidRune(rune(v)) {
			return 0, false
		}

		b.WriteRune(rune(v))

		return 2 + digits, true
	default:
		if c >= '0' && c <= '3' && len(s) >= 4 && isOctal(s[2]) && isOctal(s[3]) {
			v, err := strconv.ParseUint(s[1:4], 8, 8)
			if err != nil {
				return 0, false
			}

			b.WriteByte(byte(v))

			return 4, true
		}

		return 0, false
	}

	return 2, true
}

func isOctal(c byte) bool { return c >= '0' && c <= '7' }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}
