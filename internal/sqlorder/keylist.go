package sqlorder

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// rewrite puts the clicked column (written name) first in an ORDER BY's
// keys, dropping its old key (by name or ordinal, keeping that key's
// COLLATE) and keeping the others byte for byte.
//
// Comments move with the key they follow: the text between a key and
// its comma, and a line comment on the same line after that comma
// (listItem). The rest of each separator (the gap: line breaks,
// indentation, other comments) stays in its place in the list.
func (lq *lastQuery) rewrite(keys []keyNode, name string, path []string, ordinal, byOrd int, desc bool, kw keywords) ([]Edit, error) {
	if len(keys) == 0 {
		return nil, errUnplaced
	}

	clicked := listItem{text: name + kw.dir(desc)}
	items := make([]listItem, 0, len(keys)+1)
	gaps := make([]string, 0, len(keys))
	matched := false

	for i, k := range keys {
		it := listItem{text: lq.sql[k.start:k.end]}

		if i+1 < len(keys) {
			var (
				gap string
				ok  bool
			)

			it.pre, it.post, gap, ok = splitSep(lq.sql[k.end:keys[i+1].start])
			if !ok {
				return nil, errUnplaced
			}

			gaps = append(gaps, gap)
		}

		if !lq.sameKey(k, path, ordinal, byOrd) {
			items = append(items, it)

			continue
		}

		if k.collate != "" {
			clicked.text = name + " " + k.collate + kw.dir(desc)
		}

		clicked.pre += it.pre
		clicked.post = joinLineComments(clicked.post, it.post)
		matched = true
	}

	if !matched {
		gaps = append([]string{" "}, gaps...)
	}

	items = append([]listItem{clicked}, items...)
	gaps, extra := fitGaps(gaps, len(items)-1)

	after := lq.sql[keys[len(keys)-1].end:]

	return []Edit{{Start: keys[0].start, End: keys[len(keys)-1].end, Text: renderList(items, gaps, extra, after)}}, nil
}

// listItem is one ORDER BY key with the comments that belong to it: pre,
// the text between the key and its comma, and post, a line comment
// after the comma on the same line (blanks before it included, its line
// break not).
type listItem struct{ text, pre, post string }

// joinLineComments puts line comment b after line comment a.
func joinLineComments(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + "\n" + b
	}
}

// fitGaps cuts gaps to n: a gap past n that holds only blanks goes; one
// that holds a comment joins the gap before it, or extra when none is
// left, so no comment is lost.
func fitGaps(gaps []string, n int) (kept []string, extra string) {
	for len(gaps) > n {
		last := gaps[len(gaps)-1]
		gaps = gaps[:len(gaps)-1]

		switch {
		case blankOnly(last):
		case len(gaps) > 0:
			gaps[len(gaps)-1] += last
		default:
			extra = last + extra
		}
	}

	return gaps, extra
}

// renderList writes the keys with a comma and gaps[i] after key i, and
// extra after the last. A line comment always ends at a line break
// before the next text; after the list, only when text follows on its
// line (after).
func renderList(items []listItem, gaps []string, extra, after string) string {
	var b strings.Builder

	for i, it := range items {
		b.WriteString(it.text)
		b.WriteString(it.pre)

		if i+1 < len(items) {
			b.WriteByte(',')
			b.WriteString(it.post)

			if it.post != "" && !startsLine(gaps[i]) {
				b.WriteByte('\n')
			}

			b.WriteString(gaps[i])

			continue
		}

		tail := it.post + extra
		if it.post != "" && extra != "" && !startsLine(extra) {
			tail = it.post + "\n" + extra
		}

		b.WriteString(strings.TrimRightFunc(tail, hBlank))

		if endsInLineComment(b.String()) && after != "" && !startsLine(after) {
			b.WriteByte('\n')
		}
	}

	return strings.TrimRightFunc(b.String(), hBlank)
}

// splitSep splits the text between two keys into the first key's
// comments (pre: before the comma; post: a line comment after it on the
// same line) and the gap after them. ok is false unless sep is blanks,
// comments and exactly one comma.
func splitSep(sep string) (pre, post, gap string, ok bool) {
	at := commaAt(sep)
	if at < 0 {
		return "", "", "", false
	}

	rest := sep[at+1:]

	i := 0
	for i < len(rest) {
		r, n := utf8.DecodeRuneInString(rest[i:])
		if !hBlank(r) {
			break
		}

		i += n
	}

	if strings.HasPrefix(rest[i:], "--") || strings.HasPrefix(rest[i:], "#") {
		end := i + strings.IndexAny(rest[i:], "\r\n") // commaAt saw it end

		return sep[:at], rest[:end], rest[end:], true
	}

	return sep[:at], "", rest, true
}

// commaAt returns the byte offset of the one comma in sep, the text
// between two ORDER BY keys, skipping blanks and comments; -1 when sep
// holds anything else or not exactly one comma.
func commaAt(sep string) int {
	at := -1

	for i := 0; i < len(sep); {
		r, n := utf8.DecodeRuneInString(sep[i:])

		switch {
		case blank(r):
			i += n
		case r == ',':
			if at >= 0 {
				return -1
			}

			at = i
			i++
		case r == '#' || strings.HasPrefix(sep[i:], "--"):
			end := strings.IndexAny(sep[i:], "\r\n")
			if end < 0 {
				return -1 // a line comment the key list does not end
			}

			i += end + 1
		case strings.HasPrefix(sep[i:], "/*"):
			end := strings.Index(sep[i+2:], "*/")
			if end < 0 {
				return -1
			}

			i += end + 4
		default:
			return -1
		}
	}

	return at
}

// blank reports a character GoogleSQL skips between tokens: ASCII
// space, tab, line feed, carriage return, form feed, vertical tab and
// backspace, and Unicode spaces.
func blank(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '\f', '\v', '\b':
		return true
	}

	return r >= utf8.RuneSelf && unicode.IsSpace(r)
}

// hBlank is blank without the line breaks.
func hBlank(r rune) bool { return r != '\n' && r != '\r' && blank(r) }

func blankOnly(s string) bool { return strings.TrimFunc(s, blank) == "" }

func startsLine(s string) bool { return strings.HasPrefix(s, "\n") || strings.HasPrefix(s, "\r") }

// endsInLineComment reports whether s ends inside a -- or # comment.
func endsInLineComment(s string) bool {
	line := s[strings.LastIndexAny(s, "\r\n")+1:]

	for i := 0; i < len(line); {
		switch {
		case strings.HasPrefix(line[i:], "--") || line[i] == '#':
			return true
		case strings.HasPrefix(line[i:], "/*"):
			end := strings.Index(line[i+2:], "*/")
			if end < 0 {
				return false
			}

			i += end + 4
		default:
			i++
		}
	}

	return false
}
