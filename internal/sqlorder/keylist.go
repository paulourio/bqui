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
// its comma when it holds a comment, and a line comment on the same line
// after that comma (listItem). The rest of each separator (a slot: blanks
// before the comma, and the gap after it with line breaks, indentation
// and other comments) stays in its place in the list, so a leading-comma
// layout stays one too.
func (lq *lastQuery) rewrite(keys []keyNode, name string, path []string, ordinal, byOrd int, desc bool, kw keywords) ([]Edit, error) {
	if len(keys) == 0 {
		return nil, errUnplaced
	}

	clicked := listItem{text: name + kw.dir(desc)}
	items := make([]listItem, 0, len(keys)+1)
	slots := make([]slot, 0, len(keys))
	matched := false

	for i, k := range keys {
		it := listItem{text: lq.sql[k.start:k.end]}

		if i+1 < len(keys) {
			var (
				sl slot
				ok bool
			)

			it.pre, it.post, sl.gap, ok = splitSep(lq.sql[k.end:keys[i+1].start])
			if !ok {
				return nil, errUnplaced
			}

			if blankOnly(it.pre) {
				sl.lead, it.pre = it.pre, ""
			}

			slots = append(slots, sl)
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
		slots = append([]slot{{gap: " "}}, slots...)
	}

	items = append([]listItem{clicked}, items...)
	slots, extra := fitSlots(slots, len(items)-1)

	after := lq.sql[keys[len(keys)-1].end:]

	return []Edit{{Start: keys[0].start, End: keys[len(keys)-1].end, Text: renderList(items, slots, extra, after)}}, nil
}

// slot is the place between two keys that stays put: lead, the blanks
// before the comma (when the key's own text there is only blanks), and
// gap, the text after the comma and its key's line comment.
type slot struct{ lead, gap string }

// listItem is one ORDER BY key with the comments that belong to it: pre,
// the text between the key and its comma when it holds a comment, and
// post, a line comment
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

// fitSlots cuts slots to n: a slot past n that holds only blanks goes;
// the gap of one that holds a comment joins the gap before it, or extra
// when none is left, so no comment is lost.
func fitSlots(slots []slot, n int) (kept []slot, extra string) {
	for len(slots) > n {
		last := slots[len(slots)-1].gap
		slots = slots[:len(slots)-1]

		switch {
		case blankOnly(last):
		case len(slots) > 0:
			slots[len(slots)-1].gap += last
		default:
			extra = last + extra
		}
	}

	return slots, extra
}

// renderList writes the keys with slots[i] and a comma after key i, and
// extra after the last. A line comment (a post) always ends at a line
// break before the next text; after the list, only when text follows on
// its line (after). pre and the gaps end any line comment they hold
// themselves: a key or a comma followed it in the query.
func renderList(items []listItem, slots []slot, extra, after string) string {
	var b strings.Builder

	for i, it := range items {
		b.WriteString(it.text)

		if i+1 < len(items) {
			if it.pre != "" {
				b.WriteString(it.pre)
			} else {
				b.WriteString(slots[i].lead)
			}

			b.WriteByte(',')
			b.WriteString(it.post)

			if it.post != "" && !startsLine(slots[i].gap) {
				b.WriteByte('\n')
			}

			b.WriteString(slots[i].gap)

			continue
		}

		b.WriteString(it.pre)

		switch {
		case it.post == "":
			b.WriteString(extra)
		case extra == "":
			b.WriteString(it.post)

			if after != "" && !startsLine(after) {
				b.WriteByte('\n')
			}
		default:
			b.WriteString(it.post)

			if !startsLine(extra) {
				b.WriteByte('\n')
			}

			b.WriteString(extra)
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
