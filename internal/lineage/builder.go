package lineage

import (
	"context"
	"sync"

	"github.com/paulourio/bqlang/lsp"
)

// Builder builds lineage graphs. It remembers the facts of the last
// build's statements (statement text → facts), so a build after an edit
// parses only the statements whose text changed. Safe for concurrent
// use; builds are serialized.
type Builder struct {
	mu   sync.Mutex
	memo map[string]*facts // the last completed build's statements only
}

// Reset forgets every remembered statement (the lineage switch turned
// off).
func (b *Builder) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.memo = nil
}

// Build builds the lineage of stmts (bqpls/statements, in document
// order). It parses: call it off the main thread. It holds bqlang's WASM
// lock only while one statement parses, and checks ctx between
// statements, returning ctx.Err() on cancel and keeping the previous
// memo. Statements that do not
// parse are counted in Notes and skipped; a bound, MaxDocBytes among
// them, stops the build at a statement and keeps what came before it.
func (b *Builder) Build(ctx context.Context, stmts []lsp.StatementInfo) (Graph, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	memo := make(map[string]*facts)

	var (
		ins    []input
		cut    Cut
		cutAt  int
		parsed int
		walked int
		bytes  int
		number int32
	)

	for i, st := range stmts {
		if err := ctx.Err(); err != nil {
			return Graph{}, err
		}

		bytes += len(st.Text)
		if bytes > MaxDocBytes {
			cut, cutAt = CutDocBytes, i

			break
		}

		f := skipped
		if mayDraw(st.Text) {
			f = b.facts(memo, st.Text, &parsed)
		}

		walked += f.walked

		switch {
		case f.cut != CutNone:
			cut, cutAt = f.cut, i
		case walked > MaxWalkNodes:
			cut, cutAt = CutWalk, i
		}

		if cut != CutNone {
			break
		}

		ins = append(ins, input{st: st, f: f})
		number += f.count
	}

	b.memo = memo

	g := link(ins)
	g.Notes.Parsed = parsed

	if cut != CutNone && g.Notes.Cut == CutNone {
		start := stmts[cutAt].Range.Start
		g.Notes.Cut, g.Notes.CutStmt = cut, number+1
		g.Notes.CutAt = Pos{Line: i32(start.Line + 1), Column: i32(start.Character + 1)}
	}

	return g, nil
}

// facts are the facts of text: from this build's memo, the last
// build's, or a parse.
func (b *Builder) facts(memo map[string]*facts, text string, parsed *int) *facts {
	if f, ok := memo[text]; ok {
		return f
	}

	f, ok := b.memo[text]
	if !ok {
		f = parse(text)
		*parsed += f.parses
	}

	memo[text] = f

	return f
}

// skipped is the facts of a statement the prefilter skips: it draws
// nothing and holds one statement.
var skipped = &facts{count: 1}
