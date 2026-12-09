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
	title         string
	titleAt       chartdata.Rect // empty when no title is drawn
	entries       []legendEntry
	width, height float64
	complete      int // fully readable entry labels
}

// packLegend places an optional title and measured keys relative to
// their box. Input is bounded by MaxSeries (three labels for a heatmap).
// Keep room for an exact overflow count. In vertical legends the title
// takes the first row; in horizontal legends it sits inline on the left
// of the first row. If including the title leaves no room for readable
// entries that would otherwise fit, the title is omitted.
func packLegend(title string, titleW float64, names []string, widths []float64, w, h, rowH float64, horizontal bool, textW func(string) float64) legendKey {
	if len(names) == 0 {
		return legendKey{}
	}

	if title != "" {
		withTitle := packLegendBody(title, titleW, names, widths, w, h, rowH, horizontal, textW)
		if len(withTitle.entries) > 0 && (withTitle.complete > 0 || !horizontal) {
			return withTitle
		}

		plain := packLegendBody("", 0, names, widths, w, h, rowH, horizontal, textW)
		if len(withTitle.entries) == 0 || plain.complete > withTitle.complete {
			return plain
		}

		return withTitle
	}

	return packLegendBody("", 0, names, widths, w, h, rowH, horizontal, textW)
}

func packLegendBody(title string, titleW float64, names []string, widths []float64, w, h, rowH float64, horizontal bool, textW func(string) float64) legendKey {
	rows := legendRowLimit(h, rowH, horizontal)
	if rows <= 0 || w < legendTextInset+textW("…") {
		return legendKey{}
	}

	title, titleAt, ok := placeLegendTitle(title, titleW, w, rowH, rows, horizontal)
	if !ok {
		return legendKey{}
	}

	entries := placeLegendEntries(titleAt, names, widths, w, rowH, rows, horizontal, textW)
	if len(entries) == 0 {
		return legendKey{}
	}

	return measureLegend(title, titleAt, entries, widths)
}

func legendRowLimit(h, rowH float64, horizontal bool) int {
	rows := int(math.Floor(h / rowH))
	if horizontal {
		return min(rows, chartLegendRows)
	}

	return rows
}

func placeLegendTitle(title string, titleW, w, rowH float64, rows int, horizontal bool) (string, chartdata.Rect, bool) {
	if title == "" {
		return "", chartdata.Rect{}, true
	}

	if !horizontal && rows < 2 {
		return "", chartdata.Rect{}, false
	}

	tw := min(min(titleW, chartLegendName), w)
	if tw <= 0 {
		return "", chartdata.Rect{}, true
	}

	return title, chartdata.Rect{X: 0, Y: 0, W: tw, H: rowH}, true
}

func placeLegendEntries(titleAt chartdata.Rect, names []string, widths []float64, w, rowH float64, rows int, horizontal bool, textW func(string) float64) []legendEntry {
	var entries []legendEntry
	next := func(width float64) (chartdata.Rect, bool) {
		x, y := nextLegendPos(entries, titleAt, width, w, rowH, horizontal)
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

	return entries
}

func nextLegendPos(entries []legendEntry, titleAt chartdata.Rect, width, w, rowH float64, horizontal bool) (x, y float64) {
	if len(entries) > 0 {
		last := entries[len(entries)-1].at
		x, y = last.X+last.W+chartLegendGap, last.Y
		if !horizontal || x+width > w {
			return 0, y + rowH
		}

		return x, y
	}

	if titleAt.W == 0 {
		return 0, 0
	}

	if !horizontal {
		return 0, rowH
	}

	x = titleAt.W + chartLegendGap
	if x+width > w {
		return 0, rowH
	}

	return x, 0
}

func measureLegend(title string, titleAt chartdata.Rect, entries []legendEntry, widths []float64) legendKey {
	key := legendKey{title: title, titleAt: titleAt, entries: entries}
	if title != "" && titleAt.W > 0 {
		key.width = max(key.width, titleAt.X+titleAt.W)
		key.height = max(key.height, titleAt.Y+titleAt.H)
	}
	for _, e := range entries {
		key.width = max(key.width, e.at.X+e.at.W)
		key.height = max(key.height, e.at.Y+e.at.H)
		if e.series >= 0 && e.at.W >= legendTextInset+widths[e.series] {
			key.complete++
		}
	}
	return key
}
