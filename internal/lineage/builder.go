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
	build sync.Mutex // serializes builds

	mu   sync.Mutex        // guards memo and gen, held only briefly
	memo map[string]*facts // the last completed build's statements only
	gen  uint64            // bumped by Reset
}

// Reset forgets every remembered statement (the lineage switch turned
// off). It never waits for a running Build: that build finishes, and
// it does not store its memo.
func (b *Builder) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.memo = nil
	b.gen++
}

// Build builds the lineage of stmts (bqpls/statements, in document
// order). It parses: call it off the main thread. It holds bqlang's WASM
// lock only while one statement or literal parses, and checks ctx
// between parses, returning ctx.Err() on cancel and keeping the
// previous memo. Statements that do not parse are counted in Notes and
// skipped; a bound, MaxDocBytes among them, stops the build at a
// statement and keeps what came before it. It links each statement as
// it parses it, so it parses nothing past the statement where a bound
// stops it.
func (b *Builder) Build(ctx context.Context, stmts []lsp.StatementInfo) (Graph, error) {
	// The generation is read before waiting for an earlier build, so a
	// Reset made after this call keeps this build from storing a memo.
	b.mu.Lock()
	gen := b.gen
	b.mu.Unlock()

	b.build.Lock()
	defer b.build.Unlock()

	b.mu.Lock()
	prev := b.memo
	b.mu.Unlock()

	r := &run{prev: prev, memo: make(map[string]*facts)}
	l := newLinker()

	var (
		cut    Cut
		cutAt  int
		cutNum int32
	)

	for i, st := range stmts {
		if err := ctx.Err(); err != nil {
			return Graph{}, err
		}

		f, c, err := r.next(ctx, st)
		if err != nil {
			return Graph{}, err
		}

		if c != CutNone {
			cut, cutAt, cutNum = c, i, l.base+1

			// A statement that alone crossed a walk bound keeps the units
			// walked before the stop.
			if f != nil && f.cut != CutNone {
				l.input(input{st: st, f: f})
			}

			break
		}

		// Link as the build goes: once a bound stops the graph, the
		// statements after it are not parsed.
		if !l.input(input{st: st, f: f}) {
			break
		}
	}

	b.mu.Lock()
	if b.gen == gen {
		b.memo = r.memo
	}
	b.mu.Unlock()

	g := l.finish()
	g.Notes.Parsed = r.parsed

	if cut != CutNone && g.Notes.Cut == CutNone {
		start := stmts[cutAt].Range.Start
		g.Notes.Cut, g.Notes.CutStmt = cut, cutNum
		g.Notes.CutAt = Pos{Line: i32(start.Line + 1), Column: i32(start.Character + 1)}
	}

	return g, nil
}

// run is one build's progress through the statements.
type run struct {
	prev, memo map[string]*facts // the last build's statements; this build's
	parsed     int               // parses run
	walked     int               // nodes walked, remembered statements included
	bytes      int               // statement text so far
}

// next gives statement st's facts, or the document-level bound that
// stops the build at it.
func (r *run) next(ctx context.Context, st lsp.StatementInfo) (*facts, Cut, error) {
	switch {
	case len(st.Text) > sqlorder.MaxSQLBytes:
		// Over the parser's limit: unparsed, and it costs no parse, so it
		// does not count toward the document bound.
		return tooLarge, CutNone, nil
	case r.bytes+len(st.Text) > MaxDocBytes:
		return nil, CutDocBytes, nil
	}

	r.bytes += len(st.Text)

	if !mayDraw(st.Text) {
		return skipped, CutNone, nil
	}

	f, err := lookup(ctx, r.prev, r.memo, st.Text, &r.parsed)
	if err != nil {
		return nil, CutNone, err
	}

	r.walked += f.walked

	switch {
	case f.cut != CutNone:
		return f, f.cut, nil
	case r.walked > MaxWalkNodes:
		return f, CutWalk, nil
	}

	return f, CutNone, nil
}

// lookup gives the facts of text: from this build's memo, the last
// build's (prev), or a parse.
func lookup(ctx context.Context, prev, memo map[string]*facts, text string, parsed *int) (*facts, error) {
	if f, ok := memo[text]; ok {
		return f, nil
	}

	f, ok := prev[text]
	if !ok {
		var err error

		if f, err = parseCtx(ctx, text); err != nil {
			return nil, err
		}

		*parsed += f.parses
	}

	memo[text] = f

	return f, nil
}

// skipped is the facts of a statement the prefilter skips: it draws
// nothing and holds one statement.
var skipped = &facts{count: 1}

// tooLarge is the facts of a statement over sqlorder.MaxSQLBytes.
var tooLarge = &facts{count: 1, failed: true}
