package lineage

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// litMap maps a byte offset in an EXECUTE IMMEDIATE literal's value to
// the statement text, so a statement parsed from the literal points the
// editor inside the literal.
type litMap struct {
	start   int32   // the literal's start (its quote or prefix)
	content int32   // where its content starts, after prefix and quotes
	exact   bool    // value bytes map one to one onto the content
	src     []int32 // value offset → statement offset, when escapes moved them
}

func (m litMap) at(off int) int32 {
	switch {
	case m.exact:
		return m.content + i32(off)
	case m.src != nil:
		if off >= 0 && off < len(m.src) {
			return m.src[off]
		}

		if len(m.src) > 0 {
			return m.src[len(m.src)-1]
		}
	}

	return m.start
}

// mapLiteral builds the offset map of a string literal written as src at
// start, whose value is value. When the decoding cannot be followed
// exactly (an unknown escape, adjacent literals 'a' 'b'), every offset
// maps to the literal's start.
func mapLiteral(src, value string, start int32) litMap {
	m := litMap{start: start}
	i, raw := 0, false

	if i < len(src) && (src[i] == 'r' || src[i] == 'R') {
		i, raw = 1, true
	}

	q := 1
	if strings.HasPrefix(src[i:], `'''`) || strings.HasPrefix(src[i:], `"""`) {
		q = 3
	}

	if len(src) < i+2*q {
		return m
	}

	content := src[i+q : len(src)-q]
	m.content = start + i32(i+q)

	if raw || !strings.Contains(content, `\`) {
		m.exact = content == value

		return m
	}

	offs := make([]int32, 0, len(value))

	for j := 0; j < len(content); {
		if content[j] != '\\' {
			offs = append(offs, m.content+i32(j))
			j++

			continue
		}

		srcLen, valLen := escapeLen(content[j:])
		if srcLen == 0 {
			return litMap{start: start}
		}

		for range valLen {
			offs = append(offs, m.content+i32(j))
		}

		j += srcLen
	}

	if len(offs) != len(value) {
		return litMap{start: start}
	}

	m.src = offs

	return m
}

// escapeLen is the source length of the escape at the start of s and the
// number of value bytes it decodes to; 0, 0 for an escape it does not
// know.
func escapeLen(s string) (srcLen, valLen int) {
	if len(s) < 2 {
		return 0, 0
	}

	switch c := s[1]; {
	case strings.IndexByte(`abfnrtv\?'"`+"`", c) >= 0:
		return 2, 1
	case c == 'x' || c == 'X':
		if hexDigits(s[2:], 2) {
			return 4, 1
		}
	case c == 'u':
		return unicodeEscape(s, 4)
	case c == 'U':
		return unicodeEscape(s, 8)
	case '0' <= c && c <= '7':
		if len(s) >= 4 && isOctal(s[2]) && isOctal(s[3]) {
			return 4, 1
		}
	}

	return 0, 0
}

// unicodeEscape measures \uXXXX or \UXXXXXXXX.
func unicodeEscape(s string, digits int) (srcLen, valLen int) {
	if !hexDigits(s[2:], digits) {
		return 0, 0
	}

	v, err := strconv.ParseUint(s[2:2+digits], 16, 32)
	if err != nil || v > utf8.MaxRune {
		return 0, 0
	}

	n := utf8.RuneLen(rune(v))
	if n < 0 {
		return 0, 0
	}

	return 2 + digits, n
}

func hexDigits(s string, n int) bool {
	if len(s) < n {
		return false
	}

	for i := range n {
		if hexValue(s[i]) < 0 {
			return false
		}
	}

	return true
}

func hexValue(c byte) int {
	switch {
	case '0' <= c && c <= '9':
		return int(c - '0')
	case 'a' <= c && c <= 'f':
		return int(c-'a') + 10
	case 'A' <= c && c <= 'F':
		return int(c-'A') + 10
	default:
		return -1
	}
}

func isOctal(c byte) bool { return '0' <= c && c <= '7' }
