package colstyle

import (
	"context"
	"strconv"
	"time"

	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/results"
)

// MaxBackgroundColumns caps the columns of one grid coloured by value:
// each costs a pass over its values and up to colorscale.MaxValues of
// memory while it is summarized.
const MaxBackgroundColumns = 16

// Scale is the summary of one column's values for its colour scale; OK
// is false when the column has no finite value.
type Scale struct {
	Stats colorscale.Stats
	OK    bool
}

// Coverage says which rows the scales come from: Rows rows of the grid
// (the rows it held when the scan ran), and whether a column had more
// than colorscale.MaxValues values, of which only the first were read.
type Coverage struct {
	Rows      int64
	Truncated bool
}

// ScanStats summarizes the values of cols (numeric leaf columns, array
// leaves included) over the rows g holds, in one ScanRows pass, for their
// colour scales: INT64 and FLOAT64 as they are, NUMERIC and BIGNUMERIC
// parsed to float64 (colour only needs float precision). NULLs and other
// values are skipped. Each column keeps at most maxValues values
// (colorscale.MaxValues when ≤ 0); past it Coverage.Truncated is set.
// It is proportional to the rows held: call it off the main thread. ctx
// is checked before each chunk.
func ScanStats(ctx context.Context, g *results.Grid, cols []results.Column, maxValues int) ([]Scale, Coverage, error) {
	if maxValues <= 0 || maxValues > colorscale.MaxValues {
		maxValues = colorscale.MaxValues
	}

	fields := g.Fields()
	vals := make([][]float64, len(cols))

	var cov Coverage

	rows, _, _ := g.Size()

	n, err := g.ScanRows(ctx, 0, rows, func(row []any) bool {
		for i, c := range cols {
			results.LeafValues(fields, row, c, func(v any) bool {
				f, text, ok := scaleValue(c.Type, v)

				switch {
				case !ok:
					return true
				case len(vals[i]) >= maxValues:
					cov.Truncated = true

					return false
				case text != "":
					if f, ok = parseScaleValue(text); !ok {
						return true
					}
				}

				vals[i] = append(vals[i], f)

				return true
			})
		}

		return true
	})
	cov.Rows = n

	if err != nil {
		return nil, cov, err
	}

	out := make([]Scale, len(cols))
	for i, vs := range vals {
		out[i].Stats, out[i].OK = colorscale.Summarize(vs)
	}

	return out, cov, nil
}

// scaleValue classifies a cell value for a colour scale: a finite INT64
// or FLOAT64 value as f, or NUMERIC and BIGNUMERIC text to parse with
// parseScaleValue once the column has room for it. NaN, ±Inf, empty text
// and other values are not ok, so they neither count toward the cap nor
// get parsed.
func scaleValue(typ string, v any) (f float64, text string, ok bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), "", typ == results.TypeInt64
	case float64:
		return x, "", typ == results.TypeFloat64 && x-x == 0 // x-x is NaN for NaN and ±Inf
	case string:
		return 0, x, x != "" && (typ == results.TypeNumeric || typ == results.TypeBigNumeric)
	default:
		return 0, "", false
	}
}

// parseScaleValue parses NUMERIC or BIGNUMERIC text to a finite float64;
// a BIGNUMERIC beyond float64's range is not ok.
func parseScaleValue(s string) (float64, bool) {
	f, err := strconv.ParseFloat(s, 64)

	return f, err == nil && f-f == 0
}

// Scan cadence while rows arrive.
const (
	// scanGrowth is the growth of the rows, in tenths of the rows last
	// scanned, that makes another scan worth it.
	scanGrowth = 10
	// scanMinGap and scanCostFactor space scans at least
	// max(scanMinGap, scanCostFactor × the last scan's duration) apart.
	scanMinGap     = time.Second
	scanCostFactor = 4
)

// NextScan decides whether another background scan is due as rows
// arrive, and when: the first scan runs at once; later ones only when the
// rows grew by at least 10% since the last scan, or when loading has
// completed with rows not yet scanned (the final scan), and never sooner
// than max(1 s, 4 × the last scan's duration) after the last one began.
// last is when the last scan began (zero: none yet), lastDur how long it
// took, rowsThen the rows it covered and rowsNow the rows held now.
func NextScan(now, last time.Time, lastDur time.Duration, rowsThen, rowsNow int64, complete bool) (at time.Time, ok bool) {
	if last.IsZero() {
		return now, true
	}

	if rowsNow <= rowsThen {
		return time.Time{}, false
	}

	grown := (rowsNow-rowsThen)*scanGrowth >= rowsThen
	if !grown && !complete {
		return time.Time{}, false
	}

	at = last.Add(max(scanMinGap, scanCostFactor*lastDur))
	if at.Before(now) {
		at = now
	}

	return at, true
}
