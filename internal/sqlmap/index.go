package sqlmap

import (
	"errors"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// Index's failures.
var (
	ErrTooLarge = errors.New("the statement is over 1 MiB")
	ErrParse    = errors.New("the statement does not parse")
	ErrNotOne   = errors.New("the text does not hold exactly one statement")
)

// Span is a byte range [Start, End) in the indexed statement text.
type Span struct{ Start, End int32 }

// Clause says where in a SELECT a reference or predicate sits.
type Clause uint8

// The clauses of a SELECT.
const (
	InSelect Clause = iota
	InFrom          // a FROM path that reads an array of a range variable
	InWhere
	InOn
	InGroup
	InHaving
	InQualify
	InOrder
	InWindow // PARTITION BY or ORDER BY of an OVER clause
	InOther  // statement-level parts (MERGE actions, SET, …)
)

// SourceKind says what a FROM item reads.
type SourceKind uint8

// The kinds of FROM items.
const (
	SrcTable    SourceKind = iota // a table or view path
	SrcCTE                        // a WITH entry
	SrcSubquery                   // (SELECT …) in FROM
	SrcUnnest                     // UNNEST(…) or an array path of a range variable
	SrcTVF                        // a table-valued function
)

// JoinFamily groups SQL join types the way the plan's JOIN steps name
// them.
type JoinFamily uint8

// The join families.
const (
	JoinInner JoinFamily = iota // JOIN, INNER JOIN
	JoinOuter                   // LEFT, RIGHT, FULL [OUTER] JOIN
	JoinCross                   // CROSS JOIN
	JoinComma                   // FROM a, b
)

// Op is a predicate's operator.
type Op uint8

// The predicate operators.
const (
	OpOther Op = iota
	OpEq
	OpNe
	OpLt
	OpLe
	OpGt
	OpGe
	OpLike
	OpIn
	OpIsNull
	OpIsNotNull
	OpBetween
	OpCall // a boolean function call
	OpBool // a bare boolean column reference
)

// Doc is the index of one statement: every part a plan stage can point
// at, with byte spans into SQL. It holds no parser node and is safe for
// concurrent reads.
type Doc struct {
	SQL     string
	Blocks  []Block
	Sources []Source
	Refs    []Ref
	Calls   []Call
	Groups  []Group
	Orders  []Order
	Limits  []Limit
	Joins   []Join
	Preds   []Pred
	Target  Target
	Cut     Cut // CutNone, or the bound that stopped the walk
	Nodes   int // syntax nodes visited

	// operands are the operands of the set operations (UNION, …), in
	// one slice, each with its operation's index; text in two operands of
	// one operation never meets in a stage's join or LIMIT.
	operands []operand
}

// operand is one operand's span in set operation op.
type operand struct {
	op   int32
	span Span
}

// apart reports whether a and b lie in different operands of one set
// operation.
func (d *Doc) apart(a, b Span) bool {
	for i := 0; i < len(d.operands); {
		op := d.operands[i].op
		ia, ib := -1, -1

		for ; i < len(d.operands) && d.operands[i].op == op; i++ {
			if s := d.operands[i].span; s.Start <= a.Start && a.End <= s.End {
				ia = i
			}

			if s := d.operands[i].span; s.Start <= b.Start && b.End <= s.End {
				ib = i
			}
		}

		if ia >= 0 && ib >= 0 && ia != ib {
			return true
		}
	}

	return false
}

// Block is one SELECT, or one pipe query.
type Block struct {
	Parent     int32     // enclosing block; -1 at the top
	outer      int32     // visible outer scope for qualified and bare names; -1 when absent
	outerScope scopeSize // outer FROM and USING names visible when this query opened
	using      []string  // column names merged by this block’s USING clauses
	Span       Span
	Pipe       bool    // a pipe query: its references are never boxed
	Sources    []int32 // its FROM items, in order
	Items      []Item  // its select list
	Group      int32   // its GROUP BY in Doc.Groups; -1 when none
	HasAgg     bool    // an aggregate call (not analytic) sits in the block
}

// scopeSize records the FROM items and USING names already in scope.
// Later items in the same FROM clause cannot supply an earlier reference.
type scopeSize struct {
	sources int
	using   int
}

// Item is one select-list entry.
type Item struct {
	Name string   // alias, or a path's last name; "*" for a star; "" unnamed
	Span Span     // the item's expression span
	Cols []string // sorted, unique column names it reads
	Agg  bool     // it holds an aggregate call
}

// Source is one FROM item.
type Source struct {
	Kind  SourceKind
	Block int32    // the block whose FROM holds it
	Path  []string // SrcTable, SrcCTE: as written, unquoted, split at "."
	Alias string   // explicit or implicit range variable; "" when none
	Span  Span     // the path (or the UNNEST, subquery, call), alias left out
	Def   int32    // SrcCTE, SrcSubquery: the block that defines its output; -1 unknown
	Cols  []string // SrcCTE, SrcSubquery: output names; nil when unknown
	// Elem is, for UNNEST(path), the reference in Doc.Refs whose array it
	// unnests; -1 otherwise.
	Elem int32
}

// Ref is a column-like path in an expression.
type Ref struct {
	scope  scopeSize // local sources visible at this reference
	Block  int32
	Src    int32  // the source a qualifier names; -1 when unqualified
	Qual   string // the qualifier when it is a range variable in scope
	Col    string // the column name, lower case
	Field  string // the struct path after the column ("f" of rec.f), lower case
	Span   Span   // the whole path, qualifier included
	Clause Clause
	Alias  bool // the name is one of the block's select-list names
}

// Path is the column and its struct fields, as a plan's READ names them
// ("totals.visits").
func (r Ref) Path() string {
	if r.Field == "" {
		return r.Col
	}

	return r.Col + "." + r.Field
}

// Call is a function call, aggregate or analytic call.
type Call struct {
	Block     int32
	Name      string // upper case, last path name ("PARSE_DATE")
	Safe      bool   // called with the SAFE. prefix
	Span      Span   // the whole call; an analytic call includes its OVER
	Agg       bool   // a known aggregate name, outside an OVER clause
	Distinct  bool
	Args      []string // sorted, unique lower-case column names under the call; "*" for COUNT(*)
	Lits      []string // normalized literal arguments, in order
	OrderDir  []bool   // ORDER BY items inside the call: true = DESC; nil when none
	LimitLit  string   // LIMIT literal inside the call
	PlainArgs bool     // every call argument is a column path or a literal
	Window    *Window  // analytic calls
}

// Window is an analytic call's OVER clause.
type Window struct {
	PartN     int
	OrderDir  []bool
	PartArgs  [][]string // column names per PARTITION BY item
	OrderArgs [][]string // column names per ORDER BY item
}

// Group is a GROUP BY clause.
type Group struct {
	Block int32
	Span  Span
	All   bool
	Items [][]string // per grouping item, its column names; ordinals,
	// aliases and GROUP BY ALL resolve to the select items they stand for
}

// Order is a query-level ORDER BY (not one inside a call or OVER).
type Order struct {
	Block int32 // the query's SELECT; -1 for a set operation
	Span  Span
	Dir   []bool
	Items [][]string
	Top   bool // the statement's outermost query
}

// Limit is a query-level LIMIT.
type Limit struct {
	Span Span
	Lit  string
	Top  bool
}

// Join is one join of a FROM clause.
type Join struct {
	Block                int32
	Span                 Span // from the join keyword to the end of ON or USING
	Type                 JoinFamily
	LeftStart, LeftEnd   int32       // Doc.Sources range [LeftStart, LeftEnd) of the join's left subtree
	RightStart, RightEnd int32       // Doc.Sources range [RightStart, RightEnd) of the join's right subtree
	Pairs                [][2]string // ON equality pairs and USING names, lower case
	PairRefs             [][2]int32  // Doc.Refs indices for each pair's two sides (-1 when none)
	Using                []string    // USING names, lower case: either side's column
	Other                bool        // ON holds conditions other than column equalities
}

// Pred is one conjunct of WHERE, HAVING, QUALIFY or a join's ON.
type Pred struct {
	Block   int32
	Span    Span
	Op      Op
	Cols    []string // column names it reads, sorted, unique
	Lits    []string // normalized literals
	TwoCols bool     // binary comparison of two direct column paths
	Clause  Clause
}

// Target is the table a DDL or DML statement writes.
type Target struct {
	Path []string // nil when the statement writes no table
	Span Span
}

// Index parses sql, which must hold exactly one statement, and indexes
// the parts a plan stage can point at. The parse runs under bqlang's
// shared WASM lock (sqlorder.ParseScript): call it off the main thread.
// A Doc whose Cut is set is partial and maps no stage.
func Index(sql string) (*Doc, error) {
	if len(sql) > MaxSQLBytes {
		return nil, ErrTooLarge
	}

	d := &Doc{SQL: sql}

	var count int

	err := sqlorder.ParseScript(sql, func(stmts []googlesql.ASTNode) {
		count = len(stmts)
		if count == 1 {
			w := newWalker(d)
			w.statement(stmts[0])
			w.finish()
		}
	})

	switch {
	case errors.Is(err, sqlorder.ErrScriptTooLarge):
		return nil, ErrTooLarge
	case err != nil:
		return nil, ErrParse
	case count != 1:
		return nil, ErrNotOne
	}

	return d, nil
}

// Text is the statement text a span covers.
func (d *Doc) Text(s Span) string { return d.SQL[s.Start:s.End] }
