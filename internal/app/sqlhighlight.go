package app

import (
	"strings"
	"unicode/utf8"
)

// SQLKind classifies a run of SQL text for coloring.
type SQLKind int

// SQL token kinds.
const (
	SQLPlain SQLKind = iota
	SQLKeyword
	SQLString
	SQLNumber
	SQLComment
	SQLFunction
)

// SQLSpan is a run of SQL text of one kind.
type SQLSpan struct {
	Text string
	Kind SQLKind
}

// MaxHighlightBytes caps the SQL text HighlightSQL tokenizes; the rest is
// one trailing plain span.
const MaxHighlightBytes = 64 << 10

// sqlKeywords are GoogleSQL's reserved keywords plus common statement
// words, upper case.
var sqlKeywords = func() map[string]bool {
	m := map[string]bool{}
	for k := range strings.FieldsSeq(`ALL AND ANY ARRAY AS ASC ASSERT_ROWS_MODIFIED AT BETWEEN BY CASE CAST
		COLLATE CONTAINS CREATE CROSS CUBE CURRENT DEFAULT DEFINE DESC DISTINCT ELSE END ENUM
		ESCAPE EXCEPT EXCLUDE EXISTS EXTRACT FALSE FETCH FOLLOWING FOR FROM FULL GROUP GROUPING
		GROUPS HASH HAVING IF IGNORE IN INNER INTERSECT INTERVAL INTO IS JOIN LATERAL LEFT LIKE
		LIMIT LOOKUP MERGE NATURAL NEW NO NOT NULL NULLS OF ON OR ORDER OUTER OVER PARTITION
		PRECEDING PROTO QUALIFY RANGE RECURSIVE RESPECT RIGHT ROLLUP ROWS SELECT SET SOME STRUCT
		TABLESAMPLE THEN TO TREAT TRUE UNBOUNDED UNION UNNEST USING WHEN WHERE WINDOW WITH WITHIN
		ALTER BEGIN CALL DECLARE DELETE DROP EXECUTE IMMEDIATE INSERT LOOP OFFSET REPLACE RETURN
		TABLE TEMP TEMPORARY TRUNCATE UPDATE VALUES VIEW WHILE`) {
		m[k] = true
	}

	return m
}()

// HighlightSQL splits sql into colored runs with one linear pass of a
// GoogleSQL lexer: comments, strings (quoted, triple-quoted, raw and
// bytes), numbers, keywords and function names (an identifier before "(").
// Backtick identifiers, other identifiers, parameters and punctuation are
// plain. Adjacent runs of one kind are merged; the spans' text always
// concatenates back to sql. Only the first MaxHighlightBytes (cut on a rune
// boundary) are tokenized: the rest is one plain span of its own, and a
// string or comment left open runs to that cut.
func HighlightSQL(sql string) []SQLSpan {
	head, rest := sql, ""
	if len(sql) > MaxHighlightBytes {
		cut := MaxHighlightBytes
		for cut > 0 && !utf8.RuneStart(sql[cut]) {
			cut--
		}

		head, rest = sql[:cut], sql[cut:]
	}

	var (
		spans []SQLSpan
		start int // where the last span starts in head
	)

	// Spans are slices of head, so merging a token into the previous span
	// re-slices instead of copying.
	for i := 0; i < len(head); {
		n, kind := sqlToken(head, i)
		if last := len(spans) - 1; last >= 0 && spans[last].Kind == kind {
			spans[last].Text = head[start : i+n]
		} else {
			start = i
			spans = append(spans, SQLSpan{Text: head[i : i+n], Kind: kind})
		}

		i += n
	}

	if rest != "" {
		spans = append(spans, SQLSpan{Text: rest, Kind: SQLPlain})
	}

	return spans
}

// sqlToken returns the length and kind of the token at s[i:] (at least 1).
func sqlToken(s string, i int) (int, SQLKind) {
	c := s[i]

	switch {
	case c == '#' || c == '-' && strings.HasPrefix(s[i:], "--"):
		if end := strings.IndexByte(s[i:], '\n'); end >= 0 {
			return end, SQLComment
		}

		return len(s) - i, SQLComment
	case c == '/' && strings.HasPrefix(s[i:], "/*"):
		if end := strings.Index(s[i+2:], "*/"); end >= 0 {
			return end + 4, SQLComment
		}

		return len(s) - i, SQLComment
	case c == '\'' || c == '"':
		return quoted(s, i, false), SQLString
	case c == '`':
		return quoted(s, i, false), SQLPlain
	case isDigit(c) || c == '.' && i+1 < len(s) && isDigit(s[i+1]):
		return number(s, i), SQLNumber
	case isIdentStart(c):
		return word(s, i)
	case c == '@':
		return skip(s, i+1, func(c byte) bool { return c == '@' || isIdentPart(c) }) - i, SQLPlain
	}

	_, size := utf8.DecodeRuneInString(s[i:])

	return size, SQLPlain
}

// word returns the length and kind of the identifier at s[i:]: a keyword,
// a function name (before "("), a string prefix with its string, or plain.
func word(s string, i int) (int, SQLKind) {
	n := skip(s, i, isIdentPart)

	if p, raw := stringPrefix(s[i:n]); p && n < len(s) && (s[n] == '\'' || s[n] == '"') {
		return n - i + quoted(s, n, raw), SQLString
	}

	switch {
	case sqlKeywords[strings.ToUpper(s[i:n])]:
		return n - i, SQLKeyword
	case n < len(s) && s[n] == '(':
		return n - i, SQLFunction
	}

	return n - i, SQLPlain
}

// skip returns the index of the first byte at or after j that is not ok.
func skip(s string, j int, ok func(byte) bool) int {
	for j < len(s) && ok(s[j]) {
		j++
	}

	return j
}

// stringPrefix reports whether ident is a string prefix (r, b, rb, br in
// any case) and whether it makes the string raw.
func stringPrefix(ident string) (prefix, raw bool) {
	switch strings.ToLower(ident) {
	case "r":
		return true, true
	case "b":
		return true, false
	case "rb", "br":
		return true, true
	}

	return false, false
}

// quoted returns the length of the quoted token at s[i:] (', ", ` or a
// triple quote), to the end of s when it is not closed. Backslash escapes
// the next byte unless raw.
func quoted(s string, i int, raw bool) int {
	q := s[i]
	delim := s[i : i+1]

	if q != '`' && strings.HasPrefix(s[i:], strings.Repeat(delim, 3)) {
		delim = strings.Repeat(delim, 3)
	}

	for j := i + len(delim); j < len(s); j++ {
		switch {
		case s[j] == '\\' && !raw:
			j++
		case strings.HasPrefix(s[j:], delim):
			return j + len(delim) - i
		}
	}

	return len(s) - i
}

// number returns the length of the numeric literal at s[i:]: decimal
// digits with an optional fraction and exponent, or 0x hex.
func number(s string, i int) int {
	if strings.HasPrefix(s[i:], "0x") || strings.HasPrefix(s[i:], "0X") {
		return skip(s, i+2, isHex) - i
	}

	j := skip(s, i, isDigit)
	if j < len(s) && s[j] == '.' {
		j = skip(s, j+1, isDigit)
	}

	if j < len(s) && (s[j] == 'e' || s[j] == 'E') {
		k := j + 1
		if k < len(s) && (s[k] == '+' || s[k] == '-') {
			k++
		}

		if k < len(s) && isDigit(s[k]) {
			j = skip(s, k, isDigit)
		}
	}

	return j - i
}

func isDigit(c byte) bool      { return c >= '0' && c <= '9' }
func isHex(c byte) bool        { return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }
func isIdentStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isIdentPart(c byte) bool  { return isIdentStart(c) || isDigit(c) }
