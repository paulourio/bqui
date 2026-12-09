// Package chartdata turns a query result into the data a chart view
// draws: the user's picks and their stored form, resolving picks against
// a result's columns, reading rows into a bounded table, aggregating
// series, and the band geometry and lookups a view needs to draw and
// hover. It is UI-agnostic and tested on Linux. Functions proportional to
// the data say so and run off the main thread; lookups are O(log n) or
// O(series).
package chartdata

import (
	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/colstyle"
)

// Limits. Each one that cuts data adds a Note naming it.
const (
	MaxY          = 32                     // Y columns in picks
	MaxPicksBytes = 16 << 10               // encoded picks
	MaxNameBytes  = 1 << 10                // one column name in picks
	MaxTitleBytes = colstyle.MaxTitleBytes // chart or legend title in picks
	MaxRows       = chart.MaxInputPoints   // 1,048,576 rows read by one chart
	// MaxChartBytes is the chart memory of the whole process: the tables,
	// builds and built charts of every window share it, reserved before
	// they allocate (see Table.Release and Chart.Release). One chart alone
	// may use all of it. Outside it: the one decoded chunk a scan holds
	// and Lines' 1 MiB of buffers and its output.
	MaxChartBytes = 128 << 20
	MaxCategories = 10_000 // distinct X values on a band axis
	MaxBreakdown  = 10_000 // distinct breakdown values tracked
	MaxSeries     = 12     // series drawn (line, bar, stacked)
	MaxBars       = 1_000  // X groups on a bar or stacked chart
	MinBarPx      = 2.0    // narrowest bar
	MaxHeatCols   = 500
	MaxHeatRows   = 100
	MaxLabelBytes = 1 << 10 // category or breakdown label kept
)
