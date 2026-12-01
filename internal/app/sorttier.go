package app

import (
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// Limits of the server sort tier.
const (
	// MaxServerSortRows caps the rows a server sort job re-reads.
	MaxServerSortRows = 1_000_000
	// MaxServerSortBytes caps the result table a server sort job reads.
	MaxServerSortBytes = 1 << 30
)

// TierKind is how a result can be sorted by a column.
type TierKind uint8

// Tiers.
const (
	TierNone           TierKind = iota // not sortable; Reason says why ("" for array columns)
	TierLocal                          // sort the rows on this Mac
	TierFetchThenLocal                 // load the remaining rows, then sort on this Mac
	TierServer                         // re-sort the job's result table with a query
	TierProbe                          // the result table's size is not known yet: probe it first
)

// Tier is SortTier's decision.
type Tier struct {
	Kind   TierKind
	Reason string // why it cannot be sorted (TierNone)
}

// TierInput is what SortTier decides from.
type TierInput struct {
	Rows      int64 // logical rows loaded
	Total     int64 // the result's rows when known (0: unknown)
	Complete  bool  // every row is loaded
	Kind      string
	Col       results.Column
	Dest      *bq.TableRef // the job's result table (nil: none, as for scripts)
	DestKnown bool         // the probe ran
	DestGone  bool         // the probe found the table expired
	DestBytes int64
	DestRows  int64
	LocalRows int64 // the local tier's row limit (results.DefaultSortLimits.Rows)
}

// Reasons shown under the disabled sort items.
const (
	ReasonServerLimits = "Sorting needs at most 1,000,000 rows and a result table under 1 GiB"
	ReasonExpired      = "The result table expired; sorting needs the rows on this Mac (at most 50,000)"
	ReasonNoTable      = "Sorting needs every row on this Mac (at most 50,000) or a query's result table"
	ReasonPreview      = "Sorting a preview needs every row loaded (at most 50,000)"
)

// SortTier decides how a result can be sorted by in.Col. It is pure.
func SortTier(in TierInput) Tier {
	if in.Col.Repeated {
		return Tier{} // columns inside arrays: no reason line (S3)
	}

	switch in.Col.Type {
	case results.TypeGeography, results.TypeJSON, results.TypeStruct:
		return Tier{Reason: in.Col.Type + " values have no order"}
	}

	local := results.Orderable(in.Col)
	limit := in.LocalRows
	if limit <= 0 {
		limit = results.DefaultSortLimits.Rows
	}

	switch {
	case local && in.Complete && in.Rows <= limit:
		return Tier{Kind: TierLocal}
	case local && !in.Complete && in.Total > 0 && in.Total <= limit:
		return Tier{Kind: TierFetchThenLocal}
	case in.Kind == RunKindPreview:
		return Tier{Reason: ReasonPreview}
	case in.Dest == nil:
		return Tier{Reason: ReasonNoTable}
	case !in.DestKnown:
		return Tier{Kind: TierProbe}
	case in.DestGone:
		return Tier{Reason: ReasonExpired}
	case in.DestRows <= MaxServerSortRows && in.DestBytes < MaxServerSortBytes:
		return Tier{Kind: TierServer}
	default:
		return Tier{Reason: ReasonServerLimits}
	}
}
