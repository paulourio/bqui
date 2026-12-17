//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// Column IDs of the result table. The name column stays first: the smoke
// check reads a row's title from column 0.
const (
	pickerColName  = "name"
	pickerColKind  = "kind"
	pickerColPlace = "place"
	pickerColMatch = "match"
)

// pickerColumns are the result table's columns at their default widths.
// Kind is as wide as its longest label in table's pill cells, and Where, the
// project and dataset, takes the table's spare width (Fill). The table
// scrolls sideways when the columns are wider than it, and they can be
// resized and reordered.
func pickerColumns(table *appkit.Table) []appkit.TableColumn {
	kind := table.PillColumnWidth("Kind", picker.KindLabels())
	return []appkit.TableColumn{
		{ID: pickerColName, Title: "Name", Width: 220, MinWidth: 120},
		{ID: pickerColKind, Title: "Kind", Width: kind, MinWidth: kind, MaxWidth: kind},
		{ID: pickerColPlace, Title: "Where", Width: 260, MinWidth: 160, Fill: true},
		{ID: pickerColMatch, Title: "Match", Width: 200, MinWidth: 100},
	}
}

type cueNSColors struct {
	text, pill objc.ID
}

// Cached NSColors for the seven semantic kind groups, one entry per appearance
// (14 colour pairs total, retained for the process lifetime).
var (
	cueLightColors [picker.CueGroupCount]cueNSColors
	cueDarkColors  [picker.CueGroupCount]cueNSColors
)

func cueColors(c picker.Cue, dark bool) (text, pill objc.ID) {
	return cueGroupColors(c.Group(), dark)
}

func cueGroupColors(g picker.CueGroup, dark bool) (text, pill objc.ID) {
	cache := &cueLightColors
	if dark {
		cache = &cueDarkColors
	}
	if cache[g].text == objc.Nil {
		cs := g.Colors(dark)
		cache[g] = cueNSColors{
			text: objc.Retain(appkit.RGB(cs.Text.R, cs.Text.G, cs.Text.B, cs.Text.A)),
			pill: objc.Retain(appkit.RGB(cs.Pill.R, cs.Pill.G, cs.Pill.B, cs.Pill.A)),
		}
	}
	return cache[g].text, cache[g].pill
}

// CellText is the table's text for one column of a result row.
func (w *pickerWindow) CellText(row int, column string) appkit.CellText {
	if row < 0 || row >= len(w.rows) {
		return appkit.CellText{}
	}
	c := w.rows[row].Cells()
	switch column {
	case pickerColKind:
		text, pill := cueColors(c.Cue, w.dark)
		return appkit.CellText{Text: c.Kind, Color: text, Pill: pill, ToolTip: c.Kind}
	case pickerColPlace:
		return appkit.CellText{Text: c.Place, Secondary: true, ToolTip: c.Place, Spans: w.boldSpans(c.Place, appkit.SystemColor("secondaryLabelColor"))}
	case pickerColMatch:
		return appkit.CellText{Text: c.Match, Mono: true, ToolTip: c.Match, Spans: w.boldSpans(c.Match, objc.Nil)}
	}
	return appkit.CellText{Text: c.Name, ToolTip: c.Name + "\n" + c.Place, Spans: w.boldSpans(c.Name, objc.Nil)}
}

// boldSpans splits text into runs in color (nil: the label color) with
// the parts the search matched in bold, or nil when nothing matched (the
// cell then shows Text). Matching is bounded by picker's MaxHighlight*
// caps.
func (w *pickerWindow) boldSpans(text string, color objc.ID) []appkit.Span {
	cuts := picker.Cuts(text, w.hl.Spans(text))
	if cuts == nil {
		return nil
	}
	spans := make([]appkit.Span, len(cuts))
	for i, c := range cuts {
		spans[i] = appkit.Span{Text: c.Text, Bold: c.Bold, Color: color}
	}
	return spans
}

// setPreview shows a preview: its header in the plain text color, then its
// body, colored as SQL when the hit's body is SQL.
func (w *pickerWindow) setPreview(head, body string, sql bool) {
	w.shownHead, w.shownBody, w.shownSQL = head, body, sql
	w.preview.SetSpans(w.previewSpans())
}

// blankPreview clears the preview and what restyling would redraw.
func (w *pickerWindow) blankPreview() {
	w.shownHead, w.shownBody, w.shownSQL = "", "", false
	w.preview.SetSpans(nil)
}

func (w *pickerWindow) previewSpans() []appkit.Span {
	spans := []appkit.Span{{Text: w.shownHead}}
	if !w.shownSQL {
		return append(spans, appkit.Span{Text: w.shownBody})
	}
	for _, sp := range app.HighlightSQL(w.shownBody) {
		spans = append(spans, appkit.Span{Text: sp.Text, Color: w.sql[sp.Kind]})
	}
	return spans
}

// restyle updates the panel for a theme or appearance change, redrawing the
// kind pills when dark mode changes and recolouring the shown preview.
func (w *pickerWindow) restyle(dark bool, sql map[app.SQLKind]objc.ID) {
	w.releaseThemeColors()
	w.sql = sql
	if w.dark != dark {
		w.dark = dark
		if w.table != nil {
			w.table.Redraw()
		}
	}
	if w.shownHead != "" {
		w.preview.SetSpans(w.previewSpans())
	}
}
