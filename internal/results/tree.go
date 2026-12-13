package results

import (
	"encoding/base64"
	"strconv"
	"strings"
	"unicode/utf8"
	"unsafe"
)

// MaxInspectorRunes caps a single value shown in the value inspector.
const MaxInspectorRunes = 64 << 10

// MaxTreeNodes caps the ValueNodes Tree materializes for one row; rows beyond
// the cap end with an explicit truncation leaf so huge arrays cannot exhaust
// memory.
const MaxTreeNodes = 50_000

// maxTreeNodes is a variable so unit tests can cross the cap cheaply.
var maxTreeNodes = MaxTreeNodes

// ValueNode is one node of a row's value tree (value inspector).
type ValueNode struct {
	Name    string // field name or "[i]"
	Path    string // dotted path with indexes, e.g. "items[2].sku"
	Type    string // GoogleSQL type ("ARRAY<STRUCT>", "STRING", ...)
	Display string // formatted value or a summary ("3 items", "4 fields"), cut at MaxInspectorRunes
	// Full is the whole formatted value when Display is cut ("" otherwise),
	// except in a BYTES node, where it holds the raw bytes (shared with the
	// row, not copied) for Value to encode: read the value with Value.
	Full     string
	Null     bool
	Children []ValueNode
}

// Tree builds the value tree of one row, stopping at MaxTreeNodes with an
// explicit truncation leaf when exceeded.
func Tree(fields []Field, row []any) []ValueNode {
	b := treeBuilder{limit: maxTreeNodes, left: maxTreeNodes}
	out := make([]ValueNode, 0, min(len(fields), maxTreeNodes))

	for i, f := range fields {
		if b.left <= 0 {
			if !b.marked {
				b.marked = true
				out = append(out, b.truncLeaf("…"))
			}

			break
		}

		var v any
		if i < len(row) {
			v = row[i]
		}

		out = append(out, b.fieldNode(f, f.Name, f.Name, v))
		if b.marked {
			break
		}
	}

	return out
}

type treeBuilder struct {
	limit  int
	left   int
	marked bool
}

func (b *treeBuilder) truncLeaf(path string) ValueNode {
	return ValueNode{
		Name:    "…",
		Path:    path,
		Display: "truncated at " + strconv.Itoa(b.limit) + " nodes; export the result for all of it",
	}
}

func (b *treeBuilder) fieldNode(f Field, name, path string, v any) ValueNode {
	if !f.Repeated {
		return b.elemNode(f, name, path, v)
	}

	b.left--

	items, _ := v.([]any)
	n := ValueNode{Name: name, Path: path, Type: "ARRAY<" + typeName(f) + ">", Display: plural(len(items), "item")}

	for i, it := range items {
		if b.left <= 0 {
			if !b.marked {
				b.marked = true
				n.Children = append(n.Children, b.truncLeaf(path+"[…]"))
			}

			break
		}

		idx := "[" + strconv.Itoa(i) + "]"
		n.Children = append(n.Children, b.elemNode(f, idx, path+idx, it))

		if b.marked {
			break
		}
	}

	return n
}

func (b *treeBuilder) elemNode(f Field, name, path string, v any) ValueNode {
	b.left--

	n := ValueNode{Name: name, Path: path, Type: typeName(f)}

	if v == nil {
		n.Display, n.Null = "null", true

		return n
	}

	if IsStructType(f.Type) {
		s, _ := v.([]any)
		n.Display = plural(len(f.Fields), "field")

		for i, c := range f.Fields {
			if b.left <= 0 {
				if !b.marked {
					b.marked = true
					n.Children = append(n.Children, b.truncLeaf(path+".…"))
				}

				break
			}

			var cv any
			if i < len(s) {
				cv = s[i]
			}

			n.Children = append(n.Children, b.fieldNode(c, c.Name, path+"."+c.Name, cv))

			if b.marked {
				break
			}
		}

		return n
	}

	// A long BYTES value keeps only a preview: its base64 text is a third
	// longer than the value, which stays in the row (Value encodes it).
	if raw, ok := v.([]byte); ok && f.Type == TypeBytes && base64.StdEncoding.EncodedLen(len(raw)) > MaxInspectorRunes {
		preview := base64.StdEncoding.EncodeToString(raw[:MaxInspectorRunes/4*3])
		n.Display = preview + "… (" + strconv.Itoa(len(raw)) + " bytes, truncated; copy the value for all of it)"
		n.Full = unsafe.String(unsafe.SliceData(raw), len(raw)) // the row's bytes, not a copy

		return n
	}

	full := FormatValue(f.Type, v)
	if n.Display = truncateRunes(full, MaxInspectorRunes); n.Display != full {
		n.Full = full // shares its bytes with Display's prefix for strings
	}

	return n
}

// Value returns the node's whole value as text: what Display shows, or
// all of it when Display is cut.
func (n *ValueNode) Value() string {
	switch {
	case n.Type == TypeBytes && n.Full != "":
		return base64.StdEncoding.EncodeToString(stringBytes(n.Full))
	case n.Full != "":
		return n.Full
	default:
		return n.Display
	}
}

// valueLen is len(n.Value()), without encoding a long BYTES value.
func (n *ValueNode) valueLen() int {
	if n.Type == TypeBytes && n.Full != "" {
		return base64.StdEncoding.EncodedLen(len(n.Full))
	}

	return len(n.Value())
}

// ValuesText writes a value tree as text, one "path<TAB>value" line per
// node without children (values whole, nulls as "null", empty arrays and
// structs as their summary), in tree order. It stops before the line
// that would take it past limit bytes and then reports cut.
func ValuesText(tree []ValueNode, limit int) (text string, cut bool) {
	var b strings.Builder

	var walk func(ns []ValueNode) bool

	walk = func(ns []ValueNode) bool {
		for i := range ns {
			n := &ns[i]
			if len(n.Children) > 0 {
				if !walk(n.Children) {
					return false
				}

				continue
			}

			if b.Len()+len(n.Path)+n.valueLen()+2 > limit {
				return false
			}

			b.WriteString(n.Path)
			b.WriteByte('\t')
			b.WriteString(n.Value())
			b.WriteByte('\n')
		}

		return true
	}

	cut = !walk(tree)

	return b.String(), cut
}

// ValuesSize is the length of ValuesText(tree, limit) for a limit that
// cuts nothing, counted without building the text.
func ValuesSize(tree []ValueNode) int {
	n := 0

	for i := range tree {
		if c := tree[i].Children; len(c) > 0 {
			n += ValuesSize(c)

			continue
		}

		n += len(tree[i].Path) + tree[i].valueLen() + 2
	}

	return n
}

// truncateRunes cuts s after limit runes, scanning only that far (a 10 MiB
// value is not converted to runes to show its first 64k).
func truncateRunes(s string, limit int) string {
	if len(s) <= limit { // bytes bound runes
		return s
	}

	i := 0
	for k := 0; k < limit && i < len(s); k++ {
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}

	if i >= len(s) {
		return s
	}

	return s[:i] + "… (truncated; copy the value for all of it)"
}

// HeavyTree reports whether a row's value tree is costly to build: more
// than limit nodes, or a value long enough to be truncated. It walks at most
// limit values, so it is cheap for any row.
func HeavyTree(fields []Field, row []any, limit int) bool {
	w := treeWalk{left: limit}

	for i, f := range fields {
		var v any
		if i < len(row) {
			v = row[i]
		}

		if w.field(f, v) {
			return true
		}
	}

	return false
}

type treeWalk struct{ left int }

// field counts f's nodes and reports whether the walk went over budget.
func (w *treeWalk) field(f Field, v any) bool {
	if !f.Repeated {
		return w.elem(f, v)
	}

	items, _ := v.([]any)
	if w.left--; w.left < 0 { // the array node; elem counts the items
		return true
	}

	for _, it := range items {
		if w.elem(f, it) {
			return true
		}
	}

	return false
}

func (w *treeWalk) elem(f Field, v any) bool {
	if w.left--; w.left < 0 {
		return true
	}

	switch s := v.(type) {
	case string:
		return len(s) > MaxInspectorRunes
	case []byte:
		return len(s) > MaxInspectorRunes/2 // shown as base64
	}

	if v == nil || !IsStructType(f.Type) {
		return false
	}

	s, _ := v.([]any)
	for i, c := range f.Fields {
		var cv any
		if i < len(s) {
			cv = s[i]
		}

		if w.field(c, cv) {
			return true
		}
	}

	return false
}

func typeName(f Field) string {
	if IsStructType(f.Type) {
		return TypeStruct
	}

	if f.Type == TypeRange && f.RangeElem != "" {
		return "RANGE<" + f.RangeElem + ">"
	}

	return f.Type
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}

	return strconv.Itoa(n) + " " + unit + "s"
}

// ColumnPath returns the value-tree path of a leaf column for the row's
// visual line sub, e.g. "items[1].tags[0]" — used to reveal the clicked
// cell in the inspector. It returns the leaf's dotted name when the line
// does not map to an element.
func ColumnPath(fields []Field, row []any, col Column, sub int) string {
	path, ok := locate(fields, row, col.Path, sub)
	if !ok {
		return col.Name
	}

	return path
}

// locate walks the leaf path, picking the array element that starts at or
// before line sub.
func locate(fields []Field, vals []any, path []int, sub int) (string, bool) {
	if len(path) == 0 {
		return "", false
	}

	f := fields[path[0]]

	var v any
	if path[0] < len(vals) {
		v = vals[path[0]]
	}

	name := f.Name

	if f.Repeated {
		if i, it, rel, ok := elementAt(f, v, sub); ok {
			name = name + "[" + strconv.Itoa(i) + "]"
			v, sub = it, rel
		} else {
			v = nil
		}
	}

	if len(path) == 1 {
		return name, true
	}

	s, _ := v.([]any)

	rest, ok := locate(f.Fields, s, path[1:], sub)
	if !ok {
		return name, true
	}

	return name + "." + rest, true
}

// elementAt finds the array element whose lines cover sub, and sub relative
// to that element.
func elementAt(f Field, v any, sub int) (index int, elem any, rel int, ok bool) {
	if sub < 0 {
		return 0, nil, 0, false
	}

	items, _ := v.([]any)
	line := 0

	for i, it := range items {
		n := elemLines(f, it)
		if sub < line+n {
			return i, it, sub - line, true
		}

		line += n
	}

	return 0, nil, 0, false
}
