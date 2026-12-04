package lineage

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Graph is one document's lineage. It holds no pointers into the parse
// and is immutable once Build returns.
type Graph struct {
	Strings []string // interned names, labels and conditions
	// Nodes are in topological order: every edge runs from a lower index
	// to a higher one.
	Nodes []Node
	// Out and Adj hold the edges in CSR form: the edges of node i are
	// Adj[Out[i]:Out[i+1]]. Out has len(Nodes)+1 entries.
	Out       []int32
	Adj       []int32
	Frames    []Frame // parents before children
	LoopReads []LoopRead
	Notes     Notes
}

// Node is one graph node.
type Node struct {
	Key     uint64 // stable identity across edits
	Name    uint32 // Strings index: table name, statement label, CTE name, result title
	Kind    NodeKind
	Op      Op // the statement kind of a box or dynamic box; OpNone otherwise
	Flags   NodeFlags
	Version uint16 // 1-based for table, temp and variable nodes; 0 otherwise
	Stmt    int32  // 1-based statement number of a box, dynamic box or result; 0 otherwise
	Parent  int32  // enclosing box of a CTE, more or final node; -1 otherwise
	Frame   int32  // innermost frame or lane holding the node; -1 at top level
	Line    int32  // editor position for clicks: 1-based line
	Column  int32  // 1-based UTF-16 column
}

// NodeKind says what a node stands for.
type NodeKind uint8

// The node kinds.
const (
	KindTable      NodeKind = iota // a table or view (written ones carry FlagWritten)
	KindTemp                       // a temp table version
	KindBox                        // a statement
	KindDynamic                    // EXECUTE IMMEDIATE that bqui cannot read, or CALL
	KindCTE                        // a top-level WITH entry
	KindMore                       // the CTEs past MaxCTEs
	KindFinal                      // the query after a top-level WITH
	KindResult                     // a query statement's result
	KindMoreTables                 // the reads of a box past MaxReadsPerBox, or past a cut
	KindVar                        // a script variable's value, set by a DECLARE, SET or FOR that reads tables
)

// NodeFlags are a node's badges and label facts.
type NodeFlags uint8

// The node flags.
const (
	FlagWritten NodeFlags = 1 << iota // a version written by a statement (permanent tables)
	FlagDynamic                       // parsed from an EXECUTE IMMEDIATE literal
	FlagUnknown                       // "?": may be a temp table that dynamic SQL created
	FlagLoop                          // ↻: reads what its loop writes later (or a recursive CTE)
	// FlagTargetLabel marks a box whose label ends with " " and the
	// table it writes, as written ("CREATE TABLE p.d.t"), so a view can
	// show that table's path as it shows the table's node.
	FlagTargetLabel
	// FlagBlock marks a variable declared inside BEGIN … END: it exists
	// only in that block.
	FlagBlock
)

// Op is a statement box's kind; its words start the box's label.
type Op uint8

// The statement kinds of boxes.
const (
	OpNone        Op = iota
	OpSelect         // SELECT (any query statement)
	OpCreateTemp     // CREATE TEMP
	OpCreateTable    // CREATE TABLE, CREATE SNAPSHOT TABLE, CREATE EXTERNAL TABLE
	OpCreateView     // CREATE VIEW, CREATE MATERIALIZED VIEW
	OpCreateModel    // CREATE MODEL
	OpInsert         // INSERT INTO
	OpMerge          // MERGE
	OpUpdate         // UPDATE
	OpDelete         // DELETE
	OpTruncate       // TRUNCATE
	OpLoad           // LOAD DATA
	OpExport         // EXPORT DATA
	OpDeclare        // DECLARE
	OpSet            // SET
	OpAssert         // ASSERT
	OpCondition      // a control-flow condition or FOR query that reads tables
	OpExecute        // EXECUTE IMMEDIATE
	OpCall           // CALL
	OpOther          // any other statement that reads tables
)

// Frame is a control-flow frame, or one lane of an IF, CASE or
// BEGIN … EXCEPTION frame.
type Frame struct {
	Key uint64
	// Label is the Strings index of the keyword: "IF", "ELSEIF", "ELSE",
	// "WHEN", "WHILE", "LOOP", "REPEAT", "FOR", "BEGIN", "EXCEPTION",
	// "CASE".
	Label  uint32
	Text   uint32 // Strings: the condition (up to MaxText), "" for none
	Kind   FrameKind
	Flags  FrameFlags
	Parent int32 // enclosing frame (a lane's is its IF, CASE or BEGIN frame); -1 at top level
	Line   int32
	Column int32
}

// FrameKind says what a frame stands for.
type FrameKind uint8

// The frame kinds.
const (
	FrameIf        FrameKind = iota // IF … ELSEIF … ELSE
	FrameCase                       // CASE
	FrameLoop                       // LOOP, WHILE, REPEAT, FOR … IN
	FrameException                  // BEGIN … EXCEPTION
	FrameLane                       // one branch of the three above
)

// laned reports a frame kind whose branches are lanes.
func (k FrameKind) laned() bool {
	return k == FrameIf || k == FrameCase || k == FrameException
}

// FrameFlags are a frame's badges.
type FrameFlags uint8

// The frame flags.
const (
	// FrameCut marks a frame that statements nested deeper than
	// MaxFrameDepth joined.
	FrameCut FrameFlags = 1 << iota
)

// LoopRead names what a ↻ box reads from its loop's previous iteration.
type LoopRead struct {
	Box  int32  // node index of the box
	Name uint32 // Strings index of the table name
}

// Notes reports what the graph leaves out.
type Notes struct {
	Dynamic       int   // dynamic boxes: EXECUTE IMMEDIATE bqui cannot read, and CALL
	FirstDynamic  Pos   // where the first one starts
	Unparsed      int   // statements that may draw something but do not parse
	FirstUnparsed Pos   // where the first one starts
	Cut           Cut   // the bound that stopped the build; CutNone when complete
	CutAt         Pos   // the statement where it stopped
	CutStmt       int32 // that statement's number
	Parsed        int   // statement texts and literals this build parsed and reached (memo misses)
}

// Pos is a 1-based editor position (UTF-16 column).
type Pos struct{ Line, Column int32 }

// Edges lists the nodes node i has edges to.
func (g *Graph) Edges(i int) []int32 { return g.Adj[g.Out[i]:g.Out[i+1]] }

// str is Strings[i], or "" when i is out of range.
func (g *Graph) str(i uint32) string {
	if int(i) < len(g.Strings) {
		return g.Strings[i]
	}

	return ""
}

// Title is node i's label as drawn, cut at MaxLabel: "3 · INSERT INTO
// agg", "temp t #2", "<Result 4>", "+12 more", "keys #2" (a variable).
func (g *Graph) Title(i int) string { return g.TitleAs(i, g.str(g.Nodes[i].Name)) }

// TitleAs is Title with name in place of node i's own name: a table
// shown with less or more of its path.
func (g *Graph) TitleAs(i int, name string) string {
	n := &g.Nodes[i]

	var s string

	switch n.Kind {
	case KindTable, KindVar:
		s = name + versionSuffix(n.Version)
	case KindTemp:
		s = "temp " + name + versionSuffix(n.Version)
	case KindBox, KindDynamic:
		s = strconv.Itoa(int(n.Stmt)) + " · " + name
	default:
		s = name
	}

	return Shorten(s, MaxLabel)
}

// versionSuffix is " #v" for versions after the first.
func versionSuffix(v uint16) string {
	if v <= 1 {
		return ""
	}

	return " #" + strconv.Itoa(int(v))
}

// FrameTitle is frame i's label as drawn: its keyword, its condition cut
// at MaxCondition, and a note when deeper blocks were merged into it.
func (g *Graph) FrameTitle(i int) string {
	f := &g.Frames[i]
	s := g.str(f.Label)

	if t := g.str(f.Text); t != "" {
		s += " " + Shorten(t, MaxCondition)
	}

	if f.Flags&FrameCut != 0 {
		s += " · deeper blocks merged"
	}

	return s
}

// Shorten cuts s to n characters (runes), ending in "…" when cut, with
// runs of white space folded to one space and none at either end.
func Shorten(s string, n int) string {
	s = fold(s)

	if n <= 0 {
		return ""
	}

	if utf8.RuneCountInString(s) <= n {
		return s
	}

	k := 0

	for i := range s {
		if k == n-1 {
			return s[:i] + "…"
		}

		k++
	}

	return s
}

// fold folds runs of white space in s to one space and trims both ends.
// It returns s itself when there is nothing to fold.
func fold(s string) string {
	clean := true
	prevSpace := true

	for _, r := range s {
		sp := unicode.IsSpace(r)
		if sp && (prevSpace || r != ' ') {
			clean = false

			break
		}

		prevSpace = sp
	}

	if clean && !prevSpace {
		return s
	}

	return strings.Join(strings.Fields(s), " ")
}

// cutText bounds a stored string at MaxText bytes, cut at a rune
// boundary and ending in "…" when cut.
func cutText(s string) string {
	if len(s) <= MaxText {
		return s
	}

	end := MaxText
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}

	return s[:end] + "…"
}
