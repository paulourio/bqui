package tomledit

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// stmtKind is what a statement of a TOML document is.
type stmtKind int

const (
	stmtHeader      stmtKind = iota // [table]
	stmtArrayHeader                 // [[table]]
	stmtKeyValue                    // key = value
)

// stmt is one header or key/value pair. Offsets are byte offsets into the
// document; lineStart is the start of its first line and lineEnd the end of
// its last line, past the newline when there is one.
type stmt struct {
	kind stmtKind

	// table is the path of the table a key/value pair sits in, or the
	// header's own path.
	table []string
	// key is the key of a key/value pair, dotted keys split.
	key []string
	// inArray marks a key/value pair under a [[table]] header.
	inArray bool
	// inline marks a value that is an inline table.
	inline bool

	lineStart, lineEnd   int
	valueStart, valueEnd int
	indent               string
	// headerEnd is a header's end: past its closing bracket.
	headerEnd int
}

func (s stmt) full() []string {
	return append(append([]string(nil), s.table...), s.key...)
}

// scanner walks a document once and records its statements. It understands
// enough TOML to find statement boundaries: strings of all four kinds,
// arrays and inline tables across lines, and comments.
type scanner struct {
	src   string
	pos   int
	line  int
	stmts []stmt
}

var errSyntax = errors.New("tomledit: not a TOML document")

// bom is the UTF-8 byte order mark. TOML decoders accept one at the start
// of a document; the scanner steps over it and edits keep it.
const bom = "\xef\xbb\xbf"

func scan(src string) ([]stmt, error) {
	s := &scanner{src: src, line: 1}
	if strings.HasPrefix(src, bom) {
		s.pos = len(bom)
	}

	var (
		table   []string
		inArray bool
	)

	for s.pos < len(s.src) {
		lineStart := s.pos
		s.skipSpace()

		if s.pos >= len(s.src) {
			break
		}

		switch s.src[s.pos] {
		case '\n', '\r', '#':
			s.skipLine()

			continue
		case '[':
			st, err := s.header(lineStart)
			if err != nil {
				return nil, err
			}

			table, inArray = st.table, st.kind == stmtArrayHeader
			s.stmts = append(s.stmts, st)
		default:
			st, err := s.keyValue(lineStart)
			if err != nil {
				return nil, err
			}

			st.table, st.inArray = table, inArray
			s.stmts = append(s.stmts, st)
		}
	}

	return s.stmts, nil
}

func (s *scanner) fail(what string) error {
	return fmt.Errorf("%w: line %d: %s", errSyntax, s.line, what)
}

func (s *scanner) skipSpace() {
	for s.pos < len(s.src) && (s.src[s.pos] == ' ' || s.src[s.pos] == '\t') {
		s.pos++
	}
}

// skipLine moves past the rest of the line and its newline.
func (s *scanner) skipLine() {
	for s.pos < len(s.src) && s.src[s.pos] != '\n' {
		s.pos++
	}

	if s.pos < len(s.src) {
		s.pos++
		s.line++
	}
}

// endLine accepts trailing spaces and a comment, then the newline or the end
// of the document.
func (s *scanner) endLine() error {
	s.skipSpace()

	if s.pos < len(s.src) && s.src[s.pos] == '#' {
		s.skipLine()

		return nil
	}

	if s.pos < len(s.src) && s.src[s.pos] == '\r' {
		s.pos++
	}

	if s.pos < len(s.src) && s.src[s.pos] != '\n' {
		return s.fail("unexpected text after a value")
	}

	s.skipLine()

	return nil
}

func (s *scanner) header(lineStart int) (stmt, error) {
	st := stmt{kind: stmtHeader, lineStart: lineStart, indent: s.src[lineStart:s.pos]}
	s.pos++

	if s.pos < len(s.src) && s.src[s.pos] == '[' {
		st.kind = stmtArrayHeader
		s.pos++
	}

	s.skipSpace()

	key, err := s.key()
	if err != nil {
		return st, err
	}

	st.table = key

	s.skipSpace()

	closing := "]"
	if st.kind == stmtArrayHeader {
		closing = "]]"
	}

	if !strings.HasPrefix(s.src[s.pos:], closing) {
		return st, s.fail("unterminated table header")
	}

	s.pos += len(closing)
	st.headerEnd = s.pos

	if err := s.endLine(); err != nil {
		return st, err
	}

	st.lineEnd = s.pos

	return st, nil
}

func (s *scanner) keyValue(lineStart int) (stmt, error) {
	st := stmt{kind: stmtKeyValue, lineStart: lineStart, indent: s.src[lineStart:s.pos]}

	key, err := s.key()
	if err != nil {
		return st, err
	}

	st.key = key

	s.skipSpace()

	if s.pos >= len(s.src) || s.src[s.pos] != '=' {
		return st, s.fail("expected = after a key")
	}

	s.pos++
	s.skipSpace()

	st.valueStart = s.pos
	st.inline = s.pos < len(s.src) && s.src[s.pos] == '{'

	if err := s.value(); err != nil {
		return st, err
	}

	st.valueEnd = s.pos

	if err := s.endLine(); err != nil {
		return st, err
	}

	st.lineEnd = s.pos

	return st, nil
}

// key reads a dotted key: bare, "basic" and 'literal' segments.
func (s *scanner) key() ([]string, error) {
	var parts []string

	for {
		s.skipSpace()

		if s.pos >= len(s.src) {
			return nil, s.fail("expected a key")
		}

		var (
			part string
			err  error
		)

		switch s.src[s.pos] {
		case '"':
			part, err = s.basicString()
		case '\'':
			part, err = s.literalString()
		default:
			start := s.pos
			for s.pos < len(s.src) && isBare(s.src[s.pos]) {
				s.pos++
			}

			if s.pos == start {
				return nil, s.fail("expected a key")
			}

			part = s.src[start:s.pos]
		}

		if err != nil {
			return nil, err
		}

		parts = append(parts, part)

		s.skipSpace()

		if s.pos >= len(s.src) || s.src[s.pos] != '.' {
			return parts, nil
		}

		s.pos++
	}
}

func isBare(c byte) bool {
	return c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// value skips one value, which may span lines when it is an array, an
// inline table or a multi-line string.
func (s *scanner) value() error {
	depth := 0

	for s.pos < len(s.src) {
		done, err := s.valueStep(&depth)
		if done || err != nil {
			return err
		}

		if depth == 0 && s.valueEnds() {
			return nil
		}
	}

	if depth != 0 {
		return s.fail("unterminated array or inline table")
	}

	return nil
}

// valueStep moves past one string or character of a value, tracking the
// bracket depth; done is true at the newline or comment that ends it.
func (s *scanner) valueStep(depth *int) (done bool, err error) {
	if ok, err := s.skipString(); ok || err != nil {
		return false, err
	}

	switch s.src[s.pos] {
	case '[', '{':
		*depth++
		s.pos++
	case ']', '}':
		*depth--
		s.pos++

		if *depth < 0 {
			return false, s.fail("unbalanced brackets")
		}
	case '#', '\n', '\r':
		if *depth == 0 {
			s.trimValueEnd()

			return true, nil
		}

		s.skipLine() // a comment or newline inside an array
	default:
		s.pos++
	}

	return false, nil
}

// skipString moves past a string of any kind at the current position;
// ok is false when no string starts there.
func (s *scanner) skipString() (ok bool, err error) {
	rest := s.src[s.pos:]

	switch {
	case strings.HasPrefix(rest, `"""`):
		return true, s.multiline(`"""`, true)
	case strings.HasPrefix(rest, `'''`):
		return true, s.multiline(`'''`, false)
	case rest[0] == '"':
		_, err = s.basicString()

		return true, err
	case rest[0] == '\'':
		_, err = s.literalString()

		return true, err
	}

	return false, nil
}

// valueEnds reports whether a value outside brackets ends at the spaces
// that follow, because only a comment or the end of the line comes next;
// a space inside a date-time ("1979-05-27 07:32:00Z") does not end it.
func (s *scanner) valueEnds() bool {
	if s.pos >= len(s.src) || s.src[s.pos] != ' ' && s.src[s.pos] != '\t' {
		return false
	}

	save := s.pos
	s.skipSpace()

	end := s.pos >= len(s.src) || strings.IndexByte("#\r\n", s.src[s.pos]) >= 0
	s.pos = save

	return end
}

func (s *scanner) trimValueEnd() {
	for s.pos > 0 && (s.src[s.pos-1] == ' ' || s.src[s.pos-1] == '\t') {
		s.pos--
	}
}

func (s *scanner) multiline(delim string, escapes bool) error {
	s.pos += len(delim)

	for s.pos < len(s.src) {
		switch {
		case escapes && s.src[s.pos] == '\\':
			s.skipEscape()
		case strings.HasPrefix(s.src[s.pos:], delim):
			s.pos += len(delim)
			// Up to two quotes may close the string's content ("""a"""").
			for range 2 {
				if s.pos < len(s.src) && s.src[s.pos] == delim[0] {
					s.pos++
				}
			}

			return nil
		default:
			if s.src[s.pos] == '\n' {
				s.line++
			}

			s.pos++
		}
	}

	return s.fail("unterminated multi-line string")
}

func (s *scanner) skipEscape() {
	s.pos++
	if s.pos >= len(s.src) {
		return
	}

	if s.src[s.pos] == '\n' {
		s.line++
	}

	s.pos++
}

func (s *scanner) basicString() (string, error) {
	start := s.pos
	s.pos++

	for s.pos < len(s.src) {
		switch s.src[s.pos] {
		case '\\':
			s.pos += 2
		case '"':
			s.pos++

			return unescape(s.src[start+1 : s.pos-1])
		case '\n':
			return "", s.fail("newline in a string")
		default:
			s.pos++
		}
	}

	return "", s.fail("unterminated string")
}

func (s *scanner) literalString() (string, error) {
	start := s.pos + 1

	end := strings.IndexAny(s.src[start:], "'\n")
	if end < 0 || s.src[start+end] != '\'' {
		return "", s.fail("unterminated string")
	}

	s.pos = start + end + 1

	return s.src[start : start+end], nil
}

// unescape decodes the escapes of a TOML basic string.
func unescape(s string) (string, error) {
	if !strings.Contains(s, `\`) {
		return s, nil
	}

	var b strings.Builder

	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])

			continue
		}

		i++

		switch s[i] {
		case 'b':
			b.WriteByte('\b')
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'f':
			b.WriteByte('\f')
		case 'r':
			b.WriteByte('\r')
		case 'e':
			b.WriteByte(0x1b)
		case '"', '\\':
			b.WriteByte(s[i])
		case 'x', 'u', 'U':
			n := 4
			switch s[i] {
			case 'x':
				n = 2
			case 'U':
				n = 8
			}

			if i+n >= len(s) {
				return "", fmt.Errorf("%w: short \\%c escape", errSyntax, s[i])
			}

			r, err := strconv.ParseUint(s[i+1:i+1+n], 16, 32)
			if err != nil || r > utf8.MaxRune || !utf8.ValidRune(rune(r)) {
				return "", fmt.Errorf("%w: bad \\%c escape", errSyntax, s[i])
			}

			b.WriteRune(rune(r))

			i += n
		default:
			return "", fmt.Errorf("%w: unknown escape \\%c", errSyntax, s[i])
		}
	}

	return b.String(), nil
}
