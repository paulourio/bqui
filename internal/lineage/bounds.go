package lineage

import (
	"math"
	"strconv"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// Bounds of one build (see docs/lineage.md, Bounds).
const (
	// MaxDocBytes bounds the document Build parses (statement text
	// bytes, summed): the build stops at the statement that crosses it.
	// It is the parser's own limit on one text.
	MaxDocBytes = sqlorder.MaxSQLBytes
	// MaxWalkNodes bounds the syntax nodes one build visits, counting the
	// remembered statements' visits too, so the cut does not depend on
	// what the memo holds.
	MaxWalkNodes = 100_000
	// MaxWalkDepth bounds how deep the walk descends into one syntax tree.
	MaxWalkDepth = 1_000
	// MaxNodes bounds the graph's nodes.
	MaxNodes = 2_000
	// MaxEdges bounds the graph's edges.
	MaxEdges = 4_000
	// MaxCTEs bounds the CTE nodes of one statement box; the rest fold
	// into one "+N more" node.
	MaxCTEs = 300
	// MaxReadsPerBox bounds the table reads one statement box draws; the
	// rest fold into one "+N more tables" node.
	MaxReadsPerBox = 300
	// MaxFrameDepth bounds control-flow nesting; deeper statements join
	// the frame at this depth.
	MaxFrameDepth = 3
	// MaxFrames bounds the control-flow frames (lanes not counted).
	MaxFrames = 500
	// MaxDynamicDepth bounds EXECUTE IMMEDIATE literal parsing: literals
	// inside a parsed literal stay unparsed.
	MaxDynamicDepth = 1
	// MaxLiterals bounds the EXECUTE IMMEDIATE literals parsed in one
	// statement; the rest stay dynamic boxes.
	MaxLiterals = 256
	// MaxLabel is the display cut of Title, in characters.
	MaxLabel = 80
	// MaxCondition is the display cut of a condition in FrameTitle, in
	// characters.
	MaxCondition = 40
	// MaxText bounds each stored name, label or condition, in bytes
	// (plus the 3-byte ellipsis that marks a cut).
	MaxText = 1 << 10
	// MaxVarsPerUnit bounds the variables one DECLARE or SET assigns;
	// the names past it are not traced (their uses draw no edge).
	MaxVarsPerUnit = 64
	// MaxVarName bounds a traced variable's name, in bytes; a longer
	// name is not traced.
	MaxVarName = 128
)

// Cut names the bound that stopped a build.
type Cut uint8

// The bounds that can stop a build.
const (
	CutNone     Cut = iota
	CutDocBytes     // the document is over MaxDocBytes
	CutWalk         // MaxWalkNodes
	CutDepth        // MaxWalkDepth
	CutNodes        // MaxNodes
	CutEdges        // MaxEdges
	CutFrames       // MaxFrames
)

// String names the bound for logs and banners: "the 2,000-node limit".
func (c Cut) String() string {
	switch c {
	case CutNone:
		return "no limit"
	case CutDocBytes:
		return "the " + strconv.Itoa(MaxDocBytes>>20) + " MiB document limit"
	case CutWalk:
		return "the " + grouped(MaxWalkNodes) + "-node walk limit"
	case CutDepth:
		return "the " + grouped(MaxWalkDepth) + "-level nesting limit"
	case CutNodes:
		return "the " + grouped(MaxNodes) + "-node limit"
	case CutEdges:
		return "the " + grouped(MaxEdges) + "-edge limit"
	case CutFrames:
		return "the " + grouped(MaxFrames) + "-frame limit"
	default:
		return "an unknown limit"
	}
}

// grouped formats n with thousands separators: 100000 → "100,000".
func grouped(n int) string {
	s := strconv.Itoa(n)

	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}

	return s
}

// i32 converts n to int32, clamping at the int32 range; every input is
// bounded far below it by the caps above.
func i32(n int) int32 {
	switch {
	case n > math.MaxInt32:
		return math.MaxInt32
	case n < math.MinInt32:
		return math.MinInt32
	default:
		return int32(n)
	}
}
