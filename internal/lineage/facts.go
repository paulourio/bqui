package lineage

import "slices"

// facts is what one statement text yields. Plain Go values only, with
// byte offsets relative to the text, so a statement that moves in the
// document reuses them. A facts value is never changed once built.
type facts struct {
	units  []unit
	frames []frameFact
	count  int32 // statements in pre-order, this one included (numbering)
	walked int   // syntax nodes visited, literals included
	parses int   // parses run to build these facts (the text and its literals)
	failed bool  // does not parse, or is over sqlorder.MaxSQLBytes
	cut    Cut   // CutWalk or CutDepth when this statement alone crossed a walk bound
}

// unit is one statement-like thing that may draw a box: a statement, a
// condition or FOR query that reads tables, or a statement parsed from a
// literal. At block exit a unit with only frame and vars ends the
// lifetimes of local declarations without drawing a box.
type unit struct {
	op        Op
	seq       int32  // 1-based pre-order number within the facts' text
	frame     int32  // facts.frames index (a frame or a lane); -1 at top level
	offset    int32  // where the statement starts
	label     string // "INSERT INTO agg" (≤ MaxText)
	target    ref    // the written name; target.name == "" for none
	tempWrite bool   // CREATE TEMP, LOAD DATA INTO TEMP TABLE
	inPlace   bool   // the write keeps the old rows (INSERT, UPDATE, MERGE, DELETE, LOAD DATA INTO)
	query     bool   // has a result (a query without a pipe sink)
	unknown   bool   // a dynamic box
	dynamic   bool   // came from an EXECUTE IMMEDIATE literal
	reads     []ref  // the box's reads, or the final query's when hasWith
	hasWith   bool   // the statement's query has a top-level WITH
	ctes      []cte  // its entries, source order
	finalDeps []int32
	finalOff  int32
	vars      []ref  // the script variables it assigns (DECLARE, SET, FOR), names as written
	block     bool   // its variables are declared inside BEGIN … END
	scoped    bool   // its variables shadow any outer variable of the same name until exit
	exit      bool   // synthetic unit ending the lifetime of vars in a block or FOR scope
	drop      string // temp table name dropped by DROP TABLE
	uses      []span // where its own expressions may name variables, its CTEs' queries left out
}

// span is a byte range of a statement text.
type span struct{ lo, hi int32 }

// draws reports a unit worth a box on its own: whether it draws when no
// variable it may use has a traced value.
func (u *unit) draws() bool {
	return len(u.reads) > 0 || u.hasWith || u.target.name != "" || u.query || u.unknown
}

// kept reports a unit the linker must see: one that draws, assigns a
// variable (a constant assignment ends the traced value) or may use one.
func (u *unit) kept() bool {
	if u.draws() || len(u.vars) > 0 || len(u.uses) > 0 || u.drop != "" {
		return true
	}

	for i := range u.ctes {
		if len(u.ctes[i].uses) > 0 {
			return true
		}
	}

	return false
}

// ref is one table reference.
type ref struct {
	name      string // identifiers joined with "."; "_SESSION." dropped when session
	session   bool   // written _SESSION.name: a temp table only
	qualified bool   // more than one part once split at "." (never temp)
	offset    int32
}

// cte is one top-level WITH entry.
type cte struct {
	name   string
	offset int32   // its name's identifier
	reads  []ref   // outside reads, its nested CTEs and subqueries included
	deps   []int32 // earlier entries it reads
	loop   bool    // reads itself or a later entry (WITH RECURSIVE)
	uses   []span  // its query, where it may name variables
}

// frameFact is a control-flow frame or lane in the facts' text.
type frameFact struct {
	kind    FrameKind
	parent  int32  // -1 at the text's top level
	depth   uint8  // 1..MaxFrameDepth; a lane has its frame's depth
	branch  int16  // a lane's branch index in source order
	paths   int16  // a laned frame's ways through: its lanes, plus one without ELSE
	seq     int32  // the number of the control statement within the text
	label   string // keyword
	text    string // condition, white space folded, ≤ MaxText
	loopVar string // FOR loop variable scoped to this FrameLoop
	offset  int32
	cut     bool
}

// sink collects the reads of one CTE, of the final query, or of a box.
type sink struct {
	reads []ref
	deps  []int32
	seen  map[string]struct{} // dedupe by name, allocated on first read
	self  int32               // the CTE index being walked; len(ctes) for the final query; -1 for a box
	loop  bool                // a recursive self or forward reference was seen
}

func (s *sink) read(r ref) {
	if s.seen == nil {
		s.seen = make(map[string]struct{})
	}

	if _, ok := s.seen[r.name]; ok {
		return
	}

	s.seen[r.name] = struct{}{}
	s.reads = append(s.reads, r)
}

// dep records a reference to top-level CTE j.
func (s *sink) dep(j int32) {
	if s.self < 0 || j >= s.self {
		s.loop = true

		return
	}

	if !slices.Contains(s.deps, j) {
		s.deps = append(s.deps, j)
	}
}
