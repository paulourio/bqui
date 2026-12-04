package lineage

import (
	"context"
	"sync"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/sqlorder"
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
// memo. Statements that do not parse are counted in Notes and skipped;
// a bound, MaxDocBytes among them, stops the build at a statement and
// keeps what came before it. It links each statement as it parses it,
// so it parses nothing past the statement where a bound stops it.
func (b *Builder) Build(ctx context.Context, stmts []lsp.StatementInfo) (Graph, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	memo := make(map[string]*facts)

	l := newLinker()

	var (
		cut    Cut
		cutAt  int
		parsed int
		walked int
		bytes  int
	)

	for i, st := range stmts {
		if err := ctx.Err(); err != nil {
			return Graph{}, err
		}

		f := skipped

		switch {
		case len(st.Text) > sqlorder.MaxSQLBytes:
			// Over the parser's limit: unparsed, and it costs no parse,
			// so it does not count toward the document bound.
			f = tooLarge
		case bytes+len(st.Text) > MaxDocBytes:
			cut, cutAt = CutDocBytes, i
		case mayDraw(st.Text):
			f = b.facts(memo, st.Text, &parsed)
		}

		if cut != CutNone {
			break
		}

		if f != tooLarge {
			bytes += len(st.Text)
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

		// Link as the build goes: once a bound stops the graph, the
		// statements after it are not parsed.
		if !l.input(input{st: st, f: f}) {
			break
		}
	}

	b.memo = memo

	number := l.base // statements linked
	g := l.finish()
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

// tooLarge is the facts of a statement over sqlorder.MaxSQLBytes.
var tooLarge = &facts{count: 1, failed: true}
