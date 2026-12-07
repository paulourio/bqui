package sqlmap

import (
	"strconv"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// Bounds on what one index or map holds. Statement text and query plans
// come from outside the app, so each consumer of them stops at a fixed
// size and says so (Cut, Map.Note).
const (
	// MaxSQLBytes bounds the statement text Index parses: BigQuery's own
	// limit on a query.
	MaxSQLBytes = sqlorder.MaxSQLBytes
	// MaxIndexNodes bounds the syntax nodes Index visits, about 400 KiB
	// of dense SQL. Past it the index is cut and maps no stage: a part
	// cannot be proven unique on part of the tree.
	MaxIndexNodes = 100_000
	// MaxIndexDepth bounds how deep Index descends into the syntax tree.
	MaxIndexDepth = 1_000
	// MaxExprDepth bounds the nesting of one plan expression; deeper
	// expressions are opaque.
	MaxExprDepth = 64
	// MaxExprNodes bounds the nodes of one plan expression; larger
	// expressions are opaque.
	MaxExprNodes = 4_096
)

// Cut names the bound that stopped an index or a map.
type Cut uint8

// The bounds a Cut can name.
const (
	CutNone  Cut = iota
	CutNodes     // MaxIndexNodes
	CutDepth     // MaxIndexDepth
)

// String says which bound was reached, for notes and logs.
func (c Cut) String() string {
	switch c {
	case CutNone:
		return ""
	case CutNodes:
		return "the statement has over " + strconv.Itoa(MaxIndexNodes) + " syntax nodes"
	case CutDepth:
		return "the statement nests deeper than " + strconv.Itoa(MaxIndexDepth) + " levels"
	}

	return "unknown bound"
}
