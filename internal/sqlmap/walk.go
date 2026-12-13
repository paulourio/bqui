package sqlmap

import (
	"slices"
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlorder"
)

type node = googlesql.ASTNode

// walker builds a Doc from one parse. It lives only inside the
// ParseScript callback and keeps no node after it returns.
type walker struct {
	d     *Doc
	nodes int  // syntax nodes entered, for MaxIndexNodes
	depth int  // recursion depth, for MaxIndexDepth
	stop  bool // a bound was crossed: every visit returns at once

	outer int32            // nearest visible outer query block
	ctes  []map[string]cte // WITH scopes, innermost last
	colls []*[]string      // column collectors open in the current query

	lambdaArgs []string // argument names of the lambdas being walked, lower case
}

// cte is a visible WITH entry.
type cte struct {
	def  int32
	cols []string
}

func newWalker(d *Doc) *walker { return &walker{d: d, outer: -1} }

// finish records the walk's totals.
func (w *walker) finish() { w.d.Nodes = w.nodes }

// enter counts a visit and reports whether the walk may go on.
func (w *walker) enter() bool {
	if w.stop {
		return false
	}

	w.nodes++
	w.depth++

	switch {
	case w.nodes > MaxIndexNodes:
		w.cut(CutNodes)
	case w.depth > MaxIndexDepth:
		w.cut(CutDepth)
	}

	return !w.stop
}

func (w *walker) leave() { w.depth-- }

func (w *walker) cut(c Cut) {
	w.stop = true
	if w.d.Cut == CutNone {
		w.d.Cut = c
	}
}

func (w *walker) span(n node) Span {
	s, e := sqlorder.Span(n)

	return Span{int32(s), int32(e)} //nolint:gosec // offsets are under MaxSQLBytes
}

func (w *walker) text(n node) string {
	s := w.span(n)

	return w.d.SQL[s.Start:s.End]
}

// names are a path's names as GoogleSQL reads them: unquoted, and split
// at the dots a backquoted identifier holds.
func (w *walker) names(pe *googlesql.ASTPathExpression) []string {
	var out []string

	for _, c := range sqlorder.Children(pe) {
		id, ok := c.(*googlesql.ASTIdentifier)
		if !ok {
			continue
		}

		s, err := id.GetAsString()
		if err != nil {
			s = w.text(c)
		}

		out = append(out, strings.Split(s, ".")...)
	}

	return out
}

// oneIdent is a path's name when the path is one identifier, as
// GoogleSQL reads it (`t.word_count` gives t.word_count).
func (w *walker) oneIdent(pe *googlesql.ASTPathExpression) (string, bool) {
	kids := sqlorder.Children(pe)
	if len(kids) != 1 {
		return "", false
	}

	id, ok := kids[0].(*googlesql.ASTIdentifier)
	if !ok {
		return "", false
	}

	s, err := id.GetAsString()
	if err != nil {
		return w.text(id), true
	}

	return s, true
}

// statement indexes one top-level statement.
func (w *walker) statement(n node) {
	if !w.enter() {
		return
	}
	defer w.leave()

	if _, ok := n.(*googlesql.ASTQueryStatement); ok {
		for _, c := range sqlorder.Children(n) {
			if q, ok := c.(*googlesql.ASTQuery); ok {
				w.query(q, -1, -1, true)
			}
		}

		return
	}

	w.dml(n)
}

// newBlock opens a block and returns its index.
func (w *walker) newBlock(parent int32, s Span, pipe bool) int32 {
	w.d.Blocks = append(w.d.Blocks, Block{Parent: parent, outer: w.outer, outerScope: w.scopeSize(w.outer), Span: s, Pipe: pipe, Group: -1})

	return int32(len(w.d.Blocks) - 1) //nolint:gosec // bounded by MaxIndexNodes
}

func (w *walker) scopeSize(b int32) scopeSize {
	if b < 0 {
		return scopeSize{}
	}

	blk := &w.d.Blocks[b]
	return scopeSize{sources: len(blk.Sources), using: len(blk.using)}
}

// push opens a column collector; pop closes it and returns its names,
// sorted and unique.
func (w *walker) push() { w.colls = append(w.colls, &[]string{}) }

func (w *walker) pop() []string {
	c := w.colls[len(w.colls)-1]
	w.colls = w.colls[:len(w.colls)-1]

	return sortUnique(*c)
}

// collect adds a name to every open collector.
func (w *walker) collect(name string) {
	for _, c := range w.colls {
		*c = append(*c, name)
	}
}

func sortUnique(xs []string) []string {
	if len(xs) == 0 {
		return nil
	}

	slices.Sort(xs)

	return slices.Compact(xs)
}

// rangeVar finds the source a name refers to as a range variable, in b
// or an enclosing block.
func (w *walker) rangeVar(name string, b int32) (int32, bool) {
	for b >= 0 {
		blk := &w.d.Blocks[b]
		for _, s := range slices.Backward(blk.Sources) {
			if a := w.d.Sources[s].Alias; a != "" && strings.EqualFold(a, name) {
				return s, true
			}
		}

		b = blk.outer
	}

	return -1, false
}

// cteNamed finds a visible WITH entry.
func (w *walker) cteNamed(name string) (cte, bool) {
	for _, m := range slices.Backward(w.ctes) {
		if c, ok := m[strings.ToLower(name)]; ok {
			return c, true
		}
	}

	return cte{}, false
}

// outCols are a block's output names; nil when a star hides them.
func (w *walker) outCols(b int32) []string {
	if b < 0 {
		return nil
	}

	out := []string{}

	for _, it := range w.d.Blocks[b].Items {
		if it.Name == "*" {
			return nil
		}

		if it.Name != "" {
			out = append(out, strings.ToLower(it.Name))
		}
	}

	return out
}

// isItemName reports a select-list name of b.
func (w *walker) isItemName(b int32, name string) bool {
	if b < 0 {
		return false
	}

	for _, it := range w.d.Blocks[b].Items {
		if strings.EqualFold(it.Name, name) {
			return true
		}
	}

	return false
}
