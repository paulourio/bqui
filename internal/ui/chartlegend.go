package ui

import (
	"fmt"
	"math"

	"github.com/paulourio/bqui/internal/chartdata"
)

const (
	chartLegendRows = 2     // horizontal rows at most
	chartLegendName = 200.0 // longest drawn name in points
	chartLegendGap  = 14.0  // space between keys in a row
	chartSwatch     = 10.0
	legendTextInset = chartSwatch + 4
	legendPadding   = 6.0
)

type legendEntry struct {
	series int // index of the series or heat stop, -1 for "+N more"
	name   string
	at     chartdata.Rect
}

type legendKey struct {
	entries       []legendEntry
	width, height float64
	complete      int // fully readable labels
}

// packLegend places measured keys relative to their box. Input is bounded by
// MaxSeries (three labels for a heatmap). Keep room for an exact overflow count.
func packLegend(names []string, widths []float64, w, h, rowH float64, horizontal bool, textW func(string) float64) legendKey {
	rows := int(math.Floor(h / rowH))
	if horizontal {
		rows = min(rows, chartLegendRows)
	}
	if rows <= 0 || w < legendTextInset+textW("…") {
		return legendKey{}
	}

	var entries []legendEntry
	next := func(width float64) (chartdata.Rect, bool) {
		x, y := 0.0, 0.0
		if n := len(entries); n > 0 {
			last := entries[n-1].at
			x, y = last.X+last.W+chartLegendGap, last.Y
			if !horizontal || x+width > w {
				x, y = 0, y+rowH
			}
		}
		return chartdata.Rect{X: x, Y: y, W: width, H: rowH}, y+rowH <= float64(rows)*rowH && width <= w
	}

	for i, name := range names {
		at, fits := next(min(legendTextInset+min(widths[i], chartLegendName), w))
		if !fits {
			break
		}
		entries = append(entries, legendEntry{series: i, name: name, at: at})
	}

	for len(entries) < len(names) {
		text := fmt.Sprintf("+%d more", len(names)-len(entries))
		if at, fits := next(min(textW(text), w)); fits {
			entries = append(entries, legendEntry{series: -1, name: text, at: at})
			break
		}
		if len(entries) == 0 {
			break
		}
		entries = entries[:len(entries)-1]
	}

	return measureLegend(entries, widths)
}

func measureLegend(entries []legendEntry, widths []float64) legendKey {
	key := legendKey{entries: entries}
	for _, e := range entries {
		key.width = max(key.width, e.at.X+e.at.W)
		key.height = max(key.height, e.at.Y+e.at.H)
		if e.series >= 0 && e.at.W >= legendTextInset+widths[e.series] {
			key.complete++
		}
	}
	return key
}
