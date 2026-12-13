// Package tomledit changes one key of a TOML document and leaves every
// other byte alone, so comments, blank lines and key order survive an edit
// made from a form. It covers what a settings form writes: scalars and
// arrays under [table] headers, dotted keys and the top level. A key inside
// an inline table or under an array of tables ([[table]]) is refused; those
// are edited as text.
//
// Removing a key also drops the [table] header it leaves empty, when only
// blank lines follow that header.
//
// Every edit is checked: the result must decode, the key must hold the new
// value (or be gone), and every other key must decode as before. An edit
// that fails the check returns an error and the original document is kept.
package tomledit

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// ErrNotEditable is returned for a key that lives inside an inline table, a
// value, or an array of tables.
var ErrNotEditable = errors.New("tomledit: the key can only be edited as text")

// Set returns data with the key at path set to value: a bool, an integer, a
// float64, a string, or a list of those. An existing key keeps its line,
// indentation and trailing comment; a new key goes after the last key of
// its table, or in a new table at the end.
func Set(data []byte, path []string, value any) ([]byte, error) {
	enc, err := encodeValue(value)
	if err != nil {
		return nil, err
	}

	before, stmts, err := parse(data, path)
	if err != nil {
		return nil, err
	}

	src := string(data)

	var out string

	if st, ok := find(stmts, path); ok {
		out = src[:st.valueStart] + enc + src[st.valueEnd:]
	} else {
		out = insert(src, stmts, path, enc)
	}

	after, err := decode([]byte(out))
	if err != nil {
		return nil, fmt.Errorf("tomledit: setting %s broke the file: %w", strings.Join(path, "."), err)
	}

	want, _ := decode(append([]byte(encodeKey([]string{"v"})+" = "), enc...))
	if !sameValue(lookup(after, path), want["v"]) || !sameExcept(before, after, path) {
		return nil, fmt.Errorf("tomledit: setting %s changed more than that key", strings.Join(path, "."))
	}

	return []byte(out), nil
}

// Remove returns data without the key at path, and without the [table]
// header the key leaves empty, when only blank lines follow it. A missing
// key is not an error; the document is returned unchanged.
func Remove(data []byte, path []string) ([]byte, error) {
	before, stmts, err := parse(data, path)
	if err != nil {
		return nil, err
	}

	st, ok := find(stmts, path)
	if !ok {
		return data, nil
	}

	src := string(data)
	out := pruneEmptyTable(src[:st.lineStart]+src[st.lineEnd:], path[:len(path)-1])

	after, err := decode([]byte(out))
	if err != nil {
		return nil, fmt.Errorf("tomledit: removing %s broke the file: %w", strings.Join(path, "."), err)
	}

	if lookup(after, path) != nil || !sameExcept(before, after, path) {
		return nil, fmt.Errorf("tomledit: removing %s changed more than that key", strings.Join(path, "."))
	}

	return []byte(out), nil
}

// pruneEmptyTable drops the [parent] header from src when the table holds
// nothing and only blank lines follow the header: no comment under it or on
// its line, and no sub-table. A header that ends the document takes the
// blank lines above it along.
func pruneEmptyTable(src string, parent []string) string {
	if len(parent) == 0 {
		return src
	}

	doc, err := decode([]byte(src))
	if err != nil {
		return src
	}

	if sub, ok := lookup(doc, parent).(map[string]any); !ok || len(sub) > 0 {
		return src
	}

	stmts, err := scan(src)
	if err != nil {
		return src
	}

	i := slices.IndexFunc(stmts, func(st stmt) bool {
		return st.kind == stmtHeader && slices.Equal(st.table, parent)
	})
	if i < 0 {
		return src
	}

	h := stmts[i]
	if strings.TrimSpace(src[h.headerEnd:h.lineEnd]) != "" {
		return src
	}

	start, end := h.lineStart, len(src)
	if i+1 < len(stmts) {
		end = stmts[i+1].lineStart
	} else {
		start = blankLinesAbove(src, start)
	}

	if strings.TrimSpace(src[h.lineEnd:end]) != "" {
		return src
	}

	return src[:start] + src[end:]
}

// blankLinesAbove moves a line start back over the blank lines above it.
func blankLinesAbove(src string, start int) int {
	for start > 0 {
		prev := strings.LastIndex(src[:start-1], "\n") + 1
		if strings.TrimSpace(src[prev:start]) != "" {
			break
		}

		start = prev
	}

	return start
}

// Locate returns the 1-based line of the key at path, or of the header of
// the nearest enclosing table, for placing a text cursor; 0 when neither
// exists or the document does not parse.
func Locate(data []byte, path []string) int {
	stmts, err := scan(string(data))
	if err != nil {
		return 0
	}

	best, bestLen := -1, -1

	for i, st := range stmts {
		full := st.full()
		if st.kind == stmtKeyValue && slices.Equal(full, path) {
			return lineOf(data, st.lineStart+len(st.indent))
		}

		if st.kind != stmtKeyValue && len(full) > bestLen && len(full) <= len(path) && slices.Equal(full, path[:len(full)]) {
			best, bestLen = i, len(full)
		}
	}

	if best < 0 {
		return 0
	}

	return lineOf(data, stmts[best].lineStart+len(stmts[best].indent))
}

func lineOf(data []byte, off int) int {
	return bytes.Count(data[:off], []byte("\n")) + 1
}

// parse decodes the document and scans its statements, and refuses a path
// that lies inside a value or under an array of tables.
func parse(data []byte, path []string) (map[string]any, []stmt, error) {
	if len(path) == 0 {
		return nil, nil, errors.New("tomledit: empty key path")
	}

	doc, err := decode(data)
	if err != nil {
		return nil, nil, err
	}

	stmts, err := scan(string(data))
	if err != nil {
		return nil, nil, err
	}

	for _, st := range stmts {
		full := st.full()

		switch {
		case st.kind == stmtArrayHeader && len(full) <= len(path) && slices.Equal(full, path[:len(full)]):
			return nil, nil, fmt.Errorf("%w: %s is under [[%s]]", ErrNotEditable, strings.Join(path, "."), strings.Join(full, "."))
		case st.kind == stmtKeyValue && len(full) < len(path) && slices.Equal(full, path[:len(full)]):
			return nil, nil, fmt.Errorf("%w: %s is inside the value of %s", ErrNotEditable, strings.Join(path, "."), strings.Join(full, "."))
		case st.kind == stmtKeyValue && slices.Equal(full, path) && st.inline:
			return nil, nil, fmt.Errorf("%w: %s is an inline table", ErrNotEditable, strings.Join(path, "."))
		}
	}

	return doc, stmts, nil
}

func find(stmts []stmt, path []string) (stmt, bool) {
	for _, st := range stmts {
		if st.kind == stmtKeyValue && !st.inArray && slices.Equal(st.full(), path) {
			return st, true
		}
	}

	return stmt{}, false
}

// insert adds "key = enc" for a key the document does not have.
func insert(src string, stmts []stmt, path []string, enc string) string {
	parent, leaf := path[:len(path)-1], path[len(path)-1]
	nl := newline(src)

	if out, ok := insertUnderHeader(src, stmts, parent, leaf, enc, nl); ok {
		return out
	}

	if out, ok := insertBesideDotted(src, stmts, parent, leaf, enc, nl); ok {
		return out
	}

	line := encodeKey([]string{leaf}) + " = " + enc + nl

	if len(parent) == 0 {
		return insertTopLevel(src, stmts, line, nl)
	}

	// A new table at the end.
	text := src
	if text != "" && !strings.HasSuffix(text, nl) {
		text += nl
	}

	if text != "" && !strings.HasSuffix(text, nl+nl) {
		text += nl
	}

	return text + "[" + encodeKey(parent) + "]" + nl + line
}

// insertUnderHeader adds the key under the parent's own [header], after its
// last key.
func insertUnderHeader(src string, stmts []stmt, parent []string, leaf, enc, nl string) (string, bool) {
	for i, st := range stmts {
		if st.kind != stmtHeader || !slices.Equal(st.table, parent) {
			continue
		}

		at, indent := st.lineEnd, ""

		for _, next := range stmts[i+1:] {
			if next.kind != stmtKeyValue {
				break
			}

			at, indent = next.lineEnd, next.indent
		}

		return splice(src, at, indent+encodeKey([]string{leaf})+" = "+enc+nl, nl), true
	}

	return "", false
}

// insertBesideDotted adds the key after the last dotted key that already
// reaches into the parent table, spelled the same way.
func insertBesideDotted(src string, stmts []stmt, parent []string, leaf, enc, nl string) (string, bool) {
	last := -1

	for i, st := range stmts {
		full := st.full()
		if st.kind == stmtKeyValue && !st.inArray && len(st.table) <= len(parent) &&
			len(full) > len(parent) && slices.Equal(full[:len(parent)], parent) {
			last = i
		}
	}

	if last < 0 {
		return "", false
	}

	st := stmts[last]
	key := append(slices.Clone(parent[len(st.table):]), leaf)

	return splice(src, st.lineEnd, st.indent+encodeKey(key)+" = "+enc+nl, nl), true
}

// insertTopLevel adds a top-level key after the last top-level key, or
// before the first header and the comment block attached to it.
func insertTopLevel(src string, stmts []stmt, line, nl string) string {
	at := -1

	for _, st := range stmts {
		if st.kind != stmtKeyValue {
			break
		}

		at = st.lineEnd
	}

	switch {
	case at >= 0:
		return splice(src, at, line, nl)
	case len(stmts) > 0:
		return splice(src, topInsertPoint(src, stmts[0].lineStart), line+nl, nl)
	default:
		return splice(src, len(src), line, nl)
	}
}

// topInsertPoint moves an insertion point placed before a header back over
// the comment lines directly above it.
func topInsertPoint(src string, header int) int {
	pos := header
	floor := 0

	if strings.HasPrefix(src, bom) {
		floor = len(bom)
	}

	for pos > floor {
		prev := max(strings.LastIndex(src[:pos-1], "\n")+1, floor)
		if !strings.HasPrefix(strings.TrimLeft(src[prev:pos], " \t"), "#") {
			break
		}

		pos = prev
	}

	return pos
}

// splice inserts text at a line boundary, adding the newline a last line
// without one needs.
func splice(src string, at int, text, nl string) string {
	head := src[:at]
	if head != "" && head != bom && !strings.HasSuffix(head, "\n") {
		head += nl
	}

	return head + text + src[at:]
}

func newline(src string) string {
	if i := strings.IndexByte(src, '\n'); i > 0 && src[i-1] == '\r' {
		return "\r\n"
	}

	return "\n"
}

func decode(data []byte) (map[string]any, error) {
	doc := map[string]any{}
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return nil, fmt.Errorf("tomledit: %w", err)
	}

	return doc, nil
}

func lookup(doc map[string]any, path []string) any {
	var cur any = doc

	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}

		cur, ok = m[p]
		if !ok {
			return nil
		}
	}

	return cur
}

// sameExcept reports whether two documents are equal once the key at path
// and any tables left empty by removing it are dropped from both.
func sameExcept(a, b map[string]any, path []string) bool {
	return sameValue(without(a, path), without(b, path))
}

// sameValue is reflect.DeepEqual, except that floats compare by their bits:
// a nan elsewhere in the file equals itself, so it does not make every
// edit fail its check.
func sameValue(a, b any) bool {
	switch a := a.(type) {
	case float64:
		b, ok := b.(float64)

		return ok && math.Float64bits(a) == math.Float64bits(b)
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}

		for k, av := range a {
			bv, ok := b[k]
			if !ok || !sameValue(av, bv) {
				return false
			}
		}

		return true
	case []any:
		b, ok := b.([]any)

		return ok && slices.EqualFunc(a, b, sameValue)
	case []map[string]any:
		b, ok := b.([]map[string]any)

		return ok && slices.EqualFunc(a, b, func(x, y map[string]any) bool { return sameValue(x, y) })
	default:
		return reflect.DeepEqual(a, b)
	}
}

func without(doc map[string]any, path []string) map[string]any {
	out := make(map[string]any, len(doc))

	for k, v := range doc {
		if k != path[0] {
			out[k] = v

			continue
		}

		sub, ok := v.(map[string]any)
		if len(path) == 1 || !ok {
			continue
		}

		if rest := without(sub, path[1:]); len(rest) > 0 {
			out[k] = rest
		}
	}

	return out
}

func encodeValue(v any) (string, error) {
	switch v.(type) {
	case bool, int, int64, float64, string, []string, []int, []int64, []float64, []bool, []any:
	default:
		return "", fmt.Errorf("tomledit: cannot write a %T", v)
	}

	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(map[string]any{"v": v}); err != nil {
		return "", fmt.Errorf("tomledit: %w", err)
	}

	enc, ok := strings.CutPrefix(strings.TrimRight(buf.String(), "\n"), "v = ")
	if !ok || strings.Contains(enc, "\n") {
		return "", fmt.Errorf("tomledit: cannot write %v on one line", v)
	}

	return enc, nil
}

// encodeKey writes a dotted key, quoting segments that are not bare.
func encodeKey(path []string) string {
	parts := make([]string, len(path))

	for i, p := range path {
		bare := p != ""

		for j := range len(p) {
			if !isBare(p[j]) {
				bare = false

				break
			}
		}

		if bare {
			parts[i] = p

			continue
		}

		var b strings.Builder

		b.WriteByte('"')

		for _, r := range p {
			switch {
			case r == '"' || r == '\\':
				b.WriteByte('\\')
				b.WriteRune(r)
			case r < 0x20 || r == 0x7f:
				fmt.Fprintf(&b, `\u%04X`, r)
			default:
				b.WriteRune(r)
			}
		}

		b.WriteByte('"')
		parts[i] = b.String()
	}

	return strings.Join(parts, ".")
}
