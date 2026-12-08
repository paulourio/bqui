//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

func TestPickerCellsFillEachColumn(t *testing.T) {
	onMain(t, func() {
		view := picker.Hit{
			Key:   picker.Key{Source: picker.Catalog, Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "v"},
			Title: "v", Place: "p.d", Object: catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "v", TableType: catalog.TableTypeView},
		}
		query := picker.Hit{Key: picker.Key{Source: picker.Queries}, Title: "daily", Place: "wb", Field: picker.SQLField, Line: 4, Excerpt: "SELECT 1"}
		w := pickerWindow{rows: []picker.Hit{view, query}}

		if got := w.CellText(0, pickerColName).Text; got != "v" {
			t.Errorf("name = %q", got)
		}
		kind := w.CellText(0, pickerColKind)
		if kind.Text != "view" || kind.Color == objc.Nil {
			t.Errorf("view kind = %q, colour %v", kind.Text, kind.Color)
		}
		if got := w.CellText(0, pickerColPlace).Text; got != "p.d" {
			t.Errorf("place = %q", got)
		}
		if got := w.CellText(1, pickerColMatch).Text; got != "L4  SELECT 1" {
			t.Errorf("match = %q", got)
		}
		if got := w.CellText(1, pickerColKind).Text; got != "query" {
			t.Errorf("query kind = %q", got)
		}
		if got := w.CellText(5, pickerColName); got.Text != "" || got.Color != objc.Nil {
			t.Errorf("out-of-range row = %+v", got)
		}
	})
}

func TestPickerPreviewColorsOnlySQLBody(t *testing.T) {
	onMain(t, func() {
		keyword := appkit.SystemColor("systemRedColor")
		w := pickerWindow{sql: map[app.SQLKind]objc.ID{app.SQLKeyword: keyword}, preview: appkit.NewTextView()}

		w.setPreview("Title\nDetail\n\n", "SELECT 1", true)
		spans := w.previewSpans()
		if len(spans) < 2 || spans[0].Text != "Title\nDetail\n\n" || spans[0].Color != objc.Nil {
			t.Fatalf("header span = %+v", spans)
		}
		var keywordColored bool
		for _, sp := range spans[1:] {
			if sp.Text == "SELECT" && sp.Color == keyword {
				keywordColored = true
			}
		}
		if !keywordColored {
			t.Errorf("SELECT is not in the keyword colour: %+v", spans)
		}

		w.setPreview("Title\nDetail\n\n", "owner: ops", false)
		plain := w.previewSpans()
		if len(plain) != 2 || plain[1].Text != "owner: ops" || plain[1].Color != objc.Nil {
			t.Errorf("metadata body not plain: %+v", plain)
		}
	})
}

func TestPickerRestyleRecolorsShownPreview(t *testing.T) {
	onMain(t, func() {
		before := appkit.SystemColor("systemRedColor")
		after := appkit.SystemColor("systemBlueColor")
		w := pickerWindow{sql: map[app.SQLKind]objc.ID{app.SQLKeyword: before}, preview: appkit.NewTextView()}
		w.setPreview("h\n", "SELECT 1", true)
		w.restyle(map[app.SQLKind]objc.ID{app.SQLKeyword: after})
		for _, sp := range w.previewSpans()[1:] {
			if sp.Text == "SELECT" && sp.Color != after {
				t.Fatalf("SELECT kept the old colour after restyle: %+v", sp)
			}
		}
	})
}
