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

// pickerColumns are the result table's columns at their default widths. The
// table scrolls sideways when they are wider than it, and the columns can be
// resized and reordered.
func pickerColumns() []appkit.TableColumn {
	return []appkit.TableColumn{
		{ID: pickerColName, Title: "Name", Width: 220, MinWidth: 120},
		{ID: pickerColKind, Title: "Kind", Width: 120, MinWidth: 80, MaxWidth: 180},
		{ID: pickerColPlace, Title: "Where", Width: 200, MinWidth: 100},
		{ID: pickerColMatch, Title: "Match", Width: 240, MinWidth: 100},
	}
}

// cueColorNames name the system colors of the kind labels. System colors
// follow the appearance without a restyle.
var cueColorNames = [...]string{
	picker.CueTable:      "systemBlueColor",
	picker.CueView:       "systemTealColor",
	picker.CueExternal:   "systemOrangeColor",
	picker.CueDataset:    "systemIndigoColor",
	picker.CueModel:      "systemPurpleColor",
	picker.CueRoutine:    "systemPinkColor",
	picker.CueShardGroup: "systemBrownColor",
	picker.CueProject:    "systemGrayColor",
	picker.CueQuery:      "systemGreenColor",
	picker.CueJob:        "systemMintColor",
	picker.CueSnapshot:   "systemCyanColor",
}

func cueColor(c picker.Cue) objc.ID {
	return appkit.SystemColor(cueColorNames[c])
}

// CellText is the table's text for one column of a result row.
func (w *pickerWindow) CellText(row int, column string) appkit.CellText {
	if row < 0 || row >= len(w.rows) {
		return appkit.CellText{}
	}
	c := w.rows[row].Cells()
	switch column {
	case pickerColKind:
		return appkit.CellText{Text: c.Kind, Color: cueColor(c.Cue), ToolTip: c.Kind}
	case pickerColPlace:
		return appkit.CellText{Text: c.Place, Secondary: true, ToolTip: c.Place}
	case pickerColMatch:
		return appkit.CellText{Text: c.Match, Mono: true, ToolTip: c.Match}
	}
	return appkit.CellText{Text: c.Name, ToolTip: c.Name + "\n" + c.Place}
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

// restyle takes the theme's SQL colors, which replace the ones the window
// held, and colors the shown preview again.
func (w *pickerWindow) restyle(sql map[app.SQLKind]objc.ID) {
	w.sql = sql
	if w.shownHead != "" {
		w.preview.SetSpans(w.previewSpans())
	}
}
