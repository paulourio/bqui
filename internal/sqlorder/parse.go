package sqlorder

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/goccy/go-googlesql"
	"github.com/paulourio/bqlang"
	"github.com/paulourio/bqlang/extensions"
)

// MaxSQLBytes bounds the SQL that Analyze and Plan parse; longer SQL is
// "not sure" and gets no edit.
const MaxSQLBytes = 1 << 20

const (
	// gcNudgeCalls and gcNudgeBytes trigger a non-blocking runtime.GC() so
	// go-googlesql finalizers reclaim C++ ParserOutput arenas inside WASM
	// linear memory before base.MemoryGrow doubles the heap.
	gcNudgeCalls = 64
	gcNudgeBytes = 4 << 20
	// largeSQLBytes is the threshold above which parses are serialized and
	// followed by synchronous finalizer draining so multiple large C++ parse
	// arenas never coexist in WASM linear memory.
	largeSQLBytes     = 64 << 10
	finalizerDrainMax = 250 * time.Millisecond
)

var (
	parserOptsOnce sync.Once
	parserOpts     *googlesql.ParserOptions
	largeParseMu   sync.Mutex

	parseCalls atomic.Uint64
	parseBytes atomic.Int64
	gcPending  atomic.Bool
)

// defaultParserOptions returns a process-wide read-only ParserOptions built
// once via bqlang.DefaultParserOptions (which uses arena-free options safe to
// reuse across parses), avoiding 168 WASM RPCs per parse.
func defaultParserOptions() *googlesql.ParserOptions {
	parserOptsOnce.Do(func() {
		parserOpts = bqlang.DefaultParserOptions()
	})

	return parserOpts
}

func maybeNudgeGC(sqlLen int) {
	calls := parseCalls.Add(1)
	bytes := parseBytes.Add(int64(sqlLen))

	if calls%gcNudgeCalls != 0 && bytes < gcNudgeBytes {
		return
	}

	if bytes >= gcNudgeBytes {
		parseBytes.Store(0)
	}

	if !gcPending.CompareAndSwap(false, true) {
		return
	}

	go func() {
		defer gcPending.Store(false)

		runtime.GC()
	}()
}

func reclaimLargeParse(sqlLen int) {
	if sqlLen < largeSQLBytes {
		return
	}

	// go-googlesql frees C++ ParserOutput arenas inside WASM linear memory
	// exclusively via runtime.SetFinalizer. Run GC and wait for the finalizer
	// queue to drain so consecutive large parses reuse linear memory instead
	// of doubling base.MemoryGrow permanently.
	done := make(chan struct{})
	func() {
		sentinel := new(byte)
		runtime.SetFinalizer(sentinel, func(*byte) { close(done) })
		runtime.KeepAlive(sentinel)
	}()

	runtime.GC()

	select {
	case <-done:
	case <-time.After(finalizerDrainMax):
	}

	// Let any finalizer queued alongside sentinel finish returning its C++ arena.
	runtime.GC()
}

// release drops references to the WASM ParserOutput and its AST nodes so
// go-googlesql's finalizer can reclaim the C++ parse arena immediately.
func (lq *lastQuery) release() {
	if lq == nil {
		return
	}

	lq.out = nil
	lq.expr = nil
	lq.orderBy = nil
	lq.limit = nil
	lq.pipes = nil
}

// RefusalError says why a query gets no ORDER BY edit; Reason completes
// "Query not changed: …".
type RefusalError struct{ Reason string }

func (r *RefusalError) Error() string { return r.Reason }

var (
	errTooLarge = &RefusalError{"the query is over 1 MiB"}
	errTemplate = &RefusalError{"the query has template tags"}
	errParse    = &RefusalError{"the query does not parse"}
	errControl  = &RefusalError{"the query is a script with control flow"}
	errNotQuery = &RefusalError{"the last statement is not a query"}
)

// lastQuery is the query of a script's last statement, split into the
// parts that decide its order.
type lastQuery struct {
	sql string
	out *googlesql.ParserOutput // owns the tree

	start, end int               // the query's bytes in sql
	expr       googlesql.ASTNode // SELECT, FROM, a set operation, (…)
	orderBy    *googlesql.ASTOrderBy
	limit      *googlesql.ASTLimitOffset
	pipes      []googlesql.ASTNode // |> operators, in order
}

// parseLast parses sql and returns its last statement's query, when that
// statement surely produced the result: a query, after no control flow.
func parseLast(sql string) (*lastQuery, error) {
	if len(sql) > MaxSQLBytes {
		return nil, errTooLarge
	}

	if els, err := extensions.ExtractTemplateElements(sql); err != nil || len(els) > 0 {
		return nil, errTemplate
	}

	out, err := googlesql.ParseScript(sql, defaultParserOptions(), nil)
	if len(sql) < largeSQLBytes {
		maybeNudgeGC(len(sql))
	}
	if err != nil {
		return nil, errParse
	}

	script, err := out.Script()
	if err != nil || script == nil {
		return nil, errParse
	}

	var stmts []googlesql.ASTNode

	for _, c := range children(script) {
		if _, ok := c.(*googlesql.ASTStatementList); ok {
			stmts = children(c)
		}
	}

	if len(stmts) == 0 {
		return nil, errNotQuery
	}

	if slices.ContainsFunc(stmts, controlFlow) {
		return nil, errControl
	}

	qs, ok := stmts[len(stmts)-1].(*googlesql.ASTQueryStatement)
	if !ok {
		return nil, errNotQuery
	}

	lq := &lastQuery{sql: sql, out: out}

	for _, c := range children(qs) {
		if q, ok := c.(*googlesql.ASTQuery); ok {
			lq.start, lq.end = span(q)
			lq.split(q)
		}
	}

	if lq.expr == nil {
		return nil, errNotQuery
	}

	return lq, nil
}

// split sorts the query's children into its parts.
func (lq *lastQuery) split(q *googlesql.ASTQuery) {
	for _, c := range children(q) {
		switch n := c.(type) {
		case *googlesql.ASTWithClause:
		case *googlesql.ASTOrderBy:
			lq.orderBy = n
		case *googlesql.ASTLimitOffset:
			lq.limit = n
		default:
			if pipe(c) {
				lq.pipes = append(lq.pipes, c)
			} else if lq.expr == nil {
				lq.expr = c
			}
		}
	}
}

// pipe reports whether n is a |> operator: every one is an ASTPipe… node.
func pipe(n googlesql.ASTNode) bool {
	return strings.HasPrefix(fmt.Sprintf("%T", n), "*googlesql.ASTPipe")
}

// controlFlow reports a top-level statement after which bqui cannot be
// sure which statement produced the result. DECLARE and SET are script
// statements but not control flow.
func controlFlow(st googlesql.ASTNode) bool {
	switch st.(type) {
	case *googlesql.ASTVariableDeclaration, *googlesql.ASTSingleAssignment, *googlesql.ASTAssignmentFromStruct:
		return false
	case *googlesql.ASTCallStatement, *googlesql.ASTExecuteImmediateStatement:
		return true
	}

	script, err := st.IsScriptStatement()

	return err != nil || script
}

// children lists n's child nodes.
func children(n googlesql.ASTNode) []googlesql.ASTNode {
	k, err := n.NumChildren()
	if err != nil {
		return nil
	}

	out := make([]googlesql.ASTNode, 0, k)

	for i := range k {
		if c, err := n.Child(i); err == nil && c != nil {
			out = append(out, c)
		}
	}

	return out
}

// span is n's byte range in the parsed SQL.
func span(n googlesql.ASTNode) (start, end int) {
	if s, err := n.StartLocation(); err == nil {
		if o, err := s.GetByteOffset(); err == nil {
			start = int(o)
		}
	}

	if e, err := n.EndLocation(); err == nil {
		if o, err := e.GetByteOffset(); err == nil {
			end = int(o)
		}
	}

	return start, end
}

// text is n's source text.
func (lq *lastQuery) text(n googlesql.ASTNode) string {
	s, e := span(n)

	return lq.sql[s:e]
}
