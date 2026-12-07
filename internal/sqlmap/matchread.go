package sqlmap

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/plan"
)

// tableCands are the table sources a READ's table name can be: those
// whose path is a suffix of the name ("samples.shakespeare" and
// "shakespeare" for "bigquery-public-data.samples.shakespeare"; a
// script's temporary "t" for "proj._script….t"). A path ending in "*"
// matches names with that prefix.
func (m *matcher) tableCands(source string) []int32 {
	parts := strings.Split(strings.ReplaceAll(source, "`", ""), ".")

	var out []int32

	for i, s := range m.d.Sources {
		if s.Kind == SrcTable && pathSuffix(s.Path, parts) {
			out = append(out, int32(i))
		}
	}

	return out
}

func pathSuffix(path, parts []string) bool {
	if len(path) == 0 || len(path) > len(parts) {
		return false
	}

	off := len(parts) - len(path)

	for j, p := range path {
		name := parts[off+j]

		if j == len(path)-1 {
			if pre, ok := strings.CutSuffix(p, "*"); ok {
				if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(pre)) {
					return false
				}

				continue
			}
		}

		if !strings.EqualFold(p, name) {
			return false
		}
	}

	return true
}

// read maps a READ of a table: the table's path, and the columns it
// lists where the statement names them.
func (st *stageMatch) read(i int, step plan.Step) {
	m := st.m

	var rd *plan.Read

	for k := range st.sv.Reads {
		if st.sv.Reads[k].Step == i {
			rd = &st.sv.Reads[k]
		}
	}

	if rd == nil || !rd.Table {
		return
	}

	cols := readCols(st.sv, i)
	cands := m.tableCands(rd.Source)

	if len(cands) > 1 {
		cands = slices.DeleteFunc(cands, func(src int32) bool { return !m.covers(src, cols) })
	}

	opts := make([]option, 0, len(cands))

	for _, src := range cands {
		s := m.d.Sources[src]
		boxes := []Box{box(s.Span, KTable, i, false)}

		for _, r := range m.owned(src) {
			if ref := m.d.Refs[r]; readsCol(cols, ref) {
				boxes = append(boxes, box(ref.Span, KColumn, i, false))
			}
		}

		opts = append(opts, option{block: s.Block, boxes: boxes})
	}

	st.choose(opts)

	for _, sub := range step.Substeps {
		if cond, ok := strings.CutPrefix(sub, "WHERE "); ok {
			st.filter(i, ParseExpr(cond))
		}
	}
}

// readsCol reports a reference to one of a READ's columns: by name, or
// by name and struct field for a dotted READ name.
func readsCol(cols []string, r Ref) bool {
	if _, ok := slices.BinarySearch(cols, r.Col); ok {
		return true
	}

	if r.Field == "" {
		return false
	}

	_, ok := slices.BinarySearch(cols, r.Col+"."+r.Field)

	return ok
}

// covers reports whether src's block names every column of a READ and no
// column the READ leaves out through src's own qualifier.
func (m *matcher) covers(src int32, cols []string) bool {
	var have []string

	for _, r := range m.owned(src) {
		ref := m.d.Refs[r]
		have = append(have, ref.Col)

		if ref.Src == src && !readsCol(cols, ref) {
			return false
		}
	}

	have = sortUnique(have)

	for _, c := range cols {
		if _, ok := slices.BinarySearch(have, c); !ok {
			if head, _, dotted := strings.Cut(c, "."); !dotted || !slices.Contains(have, head) {
				return false
			}
		}
	}

	return true
}

// owned are the references that read src's columns: qualified with its
// range variable, or unqualified in its block when no other source of
// the block may hold that name.
func (m *matcher) owned(src int32) []int {
	if o, ok := m.owns[src]; ok {
		return o
	}

	o := m.findOwned(src)
	m.owns[src] = o

	return o
}

func (m *matcher) findOwned(src int32) []int {
	s := m.d.Sources[src]
	blk := m.d.Blocks[s.Block]

	var out []int

	for i, r := range m.d.Refs {
		switch {
		case r.Src == src:
			out = append(out, i)
		case r.Src < 0 && r.Block == s.Block && !blk.Pipe && !r.Alias && r.Clause != InFrom:
			if m.ownsName(src, r.Col) {
				out = append(out, i)
			}
		}
	}

	return out
}

// ownsName reports whether an unqualified name in src's block can only
// be src's column.
func (m *matcher) ownsName(src int32, name string) bool {
	s := m.d.Sources[src]
	blk := m.d.Blocks[s.Block]

	for _, j := range m.d.Joins {
		if j.Block == s.Block && slices.Contains(j.Using, name) {
			return false
		}
	}

	if len(blk.Sources) == 1 {
		return true
	}

	if !slices.Contains(m.knownCols(src), name) {
		return false
	}

	for _, o := range blk.Sources {
		if o == src {
			continue
		}

		k := m.knownCols(o)
		if k == nil || slices.Contains(k, name) {
			return false
		}
	}

	return true
}

// knownCols are a source's column names; nil when unknown.
func (m *matcher) knownCols(src int32) []string {
	s := m.d.Sources[src]
	if s.Kind == SrcTable {
		return m.known[src]
	}

	return s.Cols
}
