package sqlmap

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/plan"
)

// readCopy is the suffix a plan gives a table read more than once in a
// stage ("shakespeare__1_").
var readCopy = regexp.MustCompile(`__\d+_$`)

// tableCands are the table sources a READ's table name can be: those
// whose path is a suffix of the name ("samples.shakespeare" and
// "shakespeare" for "bigquery-public-data.samples.shakespeare"; a
// script's temporary "t" for "proj._script….t"). A path ending in "*"
// matches names with that prefix.
func (m *matcher) tableCands(source string) []int32 {
	path := m.readPath(source)

	var out []int32

	for i, s := range m.d.Sources {
		if s.Kind == SrcTable && path.matches(s.Path) {
			out = append(out, int32(i))
		}
	}

	return out
}

// readPath prefers a table literally named with a copy suffix. Only when
// no such source exists can the suffix identify another read of a table.
func (m *matcher) readPath(source string) readTablePath {
	if path, ok := m.readPaths[source]; ok {
		return path
	}

	path := readTablePath{parts: strings.Split(strings.ReplaceAll(source, "`", ""), ".")}
	last := len(path.parts) - 1
	if suffix := readCopy.FindStringIndex(path.parts[last]); suffix != nil {
		path.literal = true
		if !slices.ContainsFunc(m.d.Sources, func(s Source) bool { return s.Kind == SrcTable && path.matches(s.Path) }) {
			path.literal = false
			path.parts[last] = path.parts[last][:suffix[0]]
		}
	}

	m.readPaths[source] = path

	return path
}

type readTablePath struct {
	parts   []string
	literal bool // a named table takes precedence over wildcard sources
}

func (p readTablePath) matches(path []string) bool {
	return pathSuffix(path, p.parts) && (!p.literal || !strings.HasSuffix(path[len(path)-1], "*"))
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

	cols := readCols(st.sv, i).names
	all := m.tableCands(rd.Source)
	cands := slices.Clone(all)

	if len(cands) > 1 {
		cands = slices.DeleteFunc(cands, func(src int32) bool { return !m.covers(src, cols) })
	}

	if n := omitted(step); n > 0 && len(all) == n+1 {
		// One READ of several identical tables (a UNION ALL, a self-join):
		// the plan says it reads all of them.
		for _, src := range all {
			st.add(m.d.Sources[src].Block, m.readBoxes(src, cols, i)...)
		}
	} else {
		st.reads = append(st.reads, tableRead{step: i, cols: cols, cands: st.whereCands(cands, step)})
	}

	for _, sub := range step.Substeps {
		if cond, ok := strings.CutPrefix(sub, "WHERE "); ok {
			st.filter(i, ParseExpr(cond))
		}
	}
}

// tableRead is a READ of a table and the sources it can be.
type tableRead struct {
	step  int
	cols  []string
	cands []int32
}

// whereCands keeps, of several candidates, those whose references the
// READ's WHERE condition names, when that condition matches one
// predicate of the statement.
func (st *stageMatch) whereCands(cands []int32, step plan.Step) []int32 {
	if len(cands) < 2 {
		return cands
	}

	for _, sub := range step.Substeps {
		cond, ok := strings.CutPrefix(sub, "WHERE ")
		if !ok {
			continue
		}

		p, _, ok := st.m.pred(st.sv.Stage, ParseExpr(cond))
		if !ok {
			continue
		}

		span := st.m.d.Preds[p].Span
		in := slices.DeleteFunc(slices.Clone(cands), func(src int32) bool {
			return !slices.ContainsFunc(st.m.owned(src), func(r int) bool {
				s := st.m.d.Refs[r].Span

				return s.Start >= span.Start && s.End <= span.End
			})
		})

		if len(in) > 0 {
			return in
		}
	}

	return cands
}

// assignReads gives each READ of the stage its source: a source can be
// read by one READ only, so a READ left with one candidate takes it and
// leaves the others; the rest settle on blocks other steps matched.
func (st *stageMatch) assignReads() {
	taken := map[int32]int{} // source -> the READ (index in st.reads) that took it

	for changed := true; changed; {
		changed = false

		for k := range st.reads {
			rd := &st.reads[k]
			rd.cands = slices.DeleteFunc(rd.cands, func(src int32) bool {
				by, ok := taken[src]

				return ok && by != k
			})

			if len(rd.cands) == 1 {
				if _, ok := taken[rd.cands[0]]; !ok {
					taken[rd.cands[0]] = k
					changed = true
				}
			}
		}
	}

	m := st.m

	for _, rd := range st.reads {
		if len(rd.cands) == 1 {
			m.readSrc[readRef{stage: st.sv.Stage, step: rd.step}] = rd.cands[0]
		}

		opts := make([]option, 0, len(rd.cands))
		for _, src := range rd.cands {
			opts = append(opts, option{block: m.d.Sources[src].Block, boxes: m.readBoxes(src, rd.cols, rd.step)})
		}

		st.choose(opts)
	}

	st.reads = nil
}

// readBoxes are a READ's boxes in one source: its path and the
// references to the columns the READ lists.
func (m *matcher) readBoxes(src int32, cols []string, step int) []Box {
	boxes := []Box{box(m.d.Sources[src].Span, KTable, step, false)}

	for _, r := range m.owned(src) {
		if readsPath(cols, m.resolve(r).path) {
			boxes = append(boxes, box(m.d.Refs[r].Span, KColumn, step, false))
		}
	}

	return boxes
}

// omittedRe is the substep a READ adds for identical tables it reads
// together ("(1 similar table omitted)").
var omittedRe = regexp.MustCompile(`^\((\d+) similar tables? omitted\)$`)

// omitted is how many identical tables a READ step reads besides the one
// it names.
func omitted(step plan.Step) int {
	for _, sub := range step.Substeps {
		if g := omittedRe.FindStringSubmatch(strings.TrimSpace(sub)); g != nil {
			n, _ := strconv.Atoi(g[1])

			return n
		}
	}

	return 0
}

// readsPath reports whether a READ's columns hold a column path: the path
// itself, a struct it lies in, or fields of it.
func readsPath(cols []string, path string) bool {
	for _, c := range cols {
		if c == path || strings.HasPrefix(path, c+".") || strings.HasPrefix(c, path+".") {
			return true
		}
	}

	return false
}

// covers reports whether src's block names every column of a READ and no
// column the READ leaves out through src's own qualifier.
func (m *matcher) covers(src int32, cols []string) bool {
	var have []string

	for _, r := range m.owned(src) {
		p := m.resolve(r).path
		have = append(have, p)

		if m.d.Refs[r].Src == src && !readsPath(cols, p) {
			return false
		}
	}

	for _, c := range cols {
		if !readsPath(have, c) {
			return false
		}
	}

	return true
}

// resolved is where a reference's value comes from: a source and the
// column path in it.
type resolved struct {
	src  int32 // -1: no source owns it for sure
	path string
}

// resolve finds a reference's source: the one its qualifier names, or for
// an unqualified name the only source of its block that can hold it. A
// reference through UNNEST(t.arr) AS e resolves to t with path arr.field.
func (m *matcher) resolve(i int) resolved {
	if r, ok := m.res[i]; ok {
		return r
	}

	m.res[i] = resolved{src: -1} // a cycle resolves to nothing

	r := m.d.Refs[i]
	res := resolved{src: r.Src, path: r.Path()}

	if r.Src < 0 {
		res.src = m.unqualifiedOwner(i, false)
	}

	if res.src >= 0 {
		if s := m.d.Sources[res.src]; s.Kind == SrcUnnest && s.Elem >= 0 && int(s.Elem) != i {
			if e := m.resolve(int(s.Elem)); e.src >= 0 {
				res = resolved{src: e.src, path: e.path + "." + res.path}
			}
		}
	}

	m.res[i] = res

	return res
}

// unqualifiedOwner checks visible scopes from nearest to farthest. A
// missing name can refer outward only when all local sources exclude it.
// Pipe queries, USING columns, and select aliases (unless requested)
// have no single owner.
func (m *matcher) unqualifiedOwner(i int, alias bool) int32 {
	r := m.d.Refs[i]
	if r.Block < 0 || (r.Alias && !alias) {
		return -1
	}

	scope := r.scope
	for block := r.Block; block >= 0; block = m.d.Blocks[block].outer {
		blk := &m.d.Blocks[block]
		if blk.Pipe || slices.Contains(blk.using[:scope.using], r.Col) {
			return -1
		}

		// Without an outer scope, a sole local source owns a bare name
		// even when no plan READ lists its columns.
		localOnly := block == r.Block && blk.outer < 0
		owner, excluded := m.scopeOwner(blk.Sources[:scope.sources], r.Col, localOnly)
		if !excluded {
			return owner
		}

		scope = blk.outerScope
	}

	return -1
}

// scopeOwner returns a unique owner, or -1 on ambiguity or missing
// evidence. excluded is true only when every source excludes the name.
func (m *matcher) scopeOwner(srcs []int32, name string, localOnly bool) (int32, bool) {
	if localOnly && len(srcs) == 1 {
		return srcs[0], false
	}

	owner := int32(-1)
	for _, s := range srcs {
		cols := m.knownCols(s)
		switch {
		case readsPath(cols.names, name):
			if owner >= 0 {
				return -1, false
			}

			owner = s
		case cols.names == nil || cols.partial:
			return -1, false
		}
	}

	return owner, owner < 0
}

// owned are the references that read src's columns.
func (m *matcher) owned(src int32) []int {
	if o, ok := m.owns[src]; ok {
		return o
	}

	var o []int

	for i := range m.d.Refs {
		if m.resolve(i).src == src {
			o = append(o, i)
		}
	}

	m.owns[src] = o

	return o
}

// knownCols gathers a table's READ columns or an array's fields.
// Unnesting a partially listed array preserves the parent's uncertainty.
func (m *matcher) knownCols(src int32) columnSet {
	s := m.d.Sources[src]

	switch {
	case s.Kind == SrcTable:
		return m.known[src]
	case s.Kind == SrcUnnest && s.Elem >= 0:
		// UNNEST sources whose elements resolve to each other form a cycle;
		// a source reached again while its columns are being computed is
		// unknown, as resolve treats a cycle.
		if m.knowing[src] {
			return columnSet{}
		}

		m.knowing[src] = true
		defer delete(m.knowing, src)

		e := m.resolve(int(s.Elem))
		if e.src < 0 {
			return columnSet{}
		}

		parent := m.knownCols(e.src)
		if parent.names == nil {
			return columnSet{}
		}

		var out []string

		for _, c := range parent.names {
			if f, ok := strings.CutPrefix(c, e.path+"."); ok {
				out = append(out, f)
			}
		}

		return columnSet{names: out, partial: parent.partial}
	}

	return columnSet{names: s.Cols}
}
