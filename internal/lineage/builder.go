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
// lock only while one statement, one batch of small statements (see
// batchBytes) or one literal parses, and checks ctx between parses,
// returning ctx.Err() on cancel and keeping the previous memo.
// Statements that do not parse are counted in Notes and skipped; a
// bound, MaxDocBytes among them, stops the build at a statement and
// keeps what came before it. It links each statement as it reaches it,
// so it parses at most one batch past the statement where a bound stops
// it.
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

	r := &run{stmts: stmts, prev: prev, memo: make(map[string]*facts)}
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

		f, c, err := r.next(ctx, i)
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
	stmts      []lsp.StatementInfo
	prev, memo map[string]*facts  // the last build's statements; this build's
	ahead      map[string]batched // parsed in an earlier statement's batch, not reached yet
	alone      map[string]bool    // in a batch that did not parse: parsed alone
	parsed     int                // statement texts and literals parsed and reached
	walked     int                // nodes walked, remembered statements included
	bytes      int                // statement text so far
}

// next gives statement i's facts, or the document-level bound that
// stops the build at it.
func (r *run) next(ctx context.Context, i int) (*facts, Cut, error) {
	st := r.stmts[i]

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
		return r.assigned(st.Text), CutNone, nil
	}

	f, err := r.lookup(ctx, i)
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

// assigned gives the facts of a statement the prefilter skips, without a
// parse: a DECLARE's or SET's variables (textAssign), else skipped.
// Remembered like parsed facts.
func (r *run) assigned(text string) *facts {
	if f, ok := r.memo[text]; ok {
		return f
	}

	f, ok := r.prev[text]
	if !ok {
		f = textAssign(text)
	}

	r.memo[text] = f

	return f
}

// lookup gives the facts of statement i: from this build's memo, the
// last build's (prev), an earlier batch, or a parse.
func (r *run) lookup(ctx context.Context, i int) (*facts, error) {
	text := r.stmts[i].Text

	if f, ok := r.memo[text]; ok {
		return f, nil
	}

	f, ok := r.prev[text]
	if !ok {
		var err error

		if f, err = r.parse(ctx, i); err != nil {
			return nil, err
		}

		r.parsed += f.parses
	}

	r.memo[text] = f

	return f, nil
}

// parse gives the facts of statement i, which no build has parsed: from
// an earlier statement's batch, or a batch starting at it.
func (r *run) parse(ctx context.Context, i int) (*facts, error) {
	text := r.stmts[i].Text

	if b, ok := r.ahead[text]; ok {
		delete(r.ahead, text)

		return withLiterals(ctx, b.f, b.pending)
	}

	if batch := r.batch(i); len(batch) > 1 {
		if bs := parseBatch(batch); bs != nil {
			if r.ahead == nil {
				r.ahead = make(map[string]batched, len(batch))
			}

			for k, t := range batch[1:] {
				r.ahead[t] = bs[k+1]
			}

			return withLiterals(ctx, bs[0].f, bs[0].pending)
		}

		if r.alone == nil {
			r.alone = make(map[string]bool, len(batch))
		}

		for _, t := range batch {
			r.alone[t] = true
		}
	}

	return parseCtx(ctx, text)
}

// batch lists the texts to parse with statement i's, its own first: the
// small statements after it that no build has parsed, up to batchStmts
// statements and batchBytes of text, within the document bound.
func (r *run) batch(i int) []string {
	first := r.stmts[i].Text
	if len(first) > batchStmtBytes || r.alone[first] {
		return nil
	}

	out := []string{first}
	seen := map[string]bool{first: true}
	size, doc := len(first), r.bytes

	for _, st := range r.stmts[i+1:] {
		t := st.Text
		if len(out) == batchStmts || len(t) > batchStmtBytes || size+len(t) > batchBytes || doc+len(t) > MaxDocBytes {
			break
		}

		doc += len(t)

		if seen[t] || !mayDraw(t) || r.alone[t] {
			continue
		}

		_, inPrev := r.prev[t]
		_, inMemo := r.memo[t]
		_, inAhead := r.ahead[t]

		if inPrev || inMemo || inAhead {
			continue
		}

		seen[t] = true
		out = append(out, t)
		size += len(t)
	}

	return out
}

// skipped is the facts of a statement the prefilter skips: it draws
// nothing and holds one statement.
var skipped = &facts{count: 1}

// tooLarge is the facts of a statement over sqlorder.MaxSQLBytes.
var tooLarge = &facts{count: 1, failed: true}
