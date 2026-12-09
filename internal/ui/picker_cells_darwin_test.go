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
		table := picker.Hit{
			Key:   picker.Key{Source: picker.Catalog, Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "t"},
			Title: "t", Place: "p.d", Object: catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "t"},
		}
		shard := picker.Hit{
			Key:   picker.Key{Source: picker.Catalog, Kind: catalog.SearchKindShardGroup, Project: "p", Dataset: "d", Name: "e_"},
			Title: "e_", Place: "p.d", Object: catalog.SearchHit{Kind: catalog.SearchKindShardGroup, Project: "p", Dataset: "d", Name: "e_"},
		}
		view := picker.Hit{
			Key:   picker.Key{Source: picker.Catalog, Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "v"},
			Title: "v", Place: "p.d", Object: catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "v", TableType: catalog.TableTypeView},
		}
		query := picker.Hit{Key: picker.Key{Source: picker.Queries}, Title: "daily", Place: "wb", Field: picker.SQLField, Line: 4, Excerpt: "SELECT 1"}
		dataset := picker.Hit{
			Key:   picker.Key{Source: picker.Catalog, Kind: catalog.SearchKindDataset, Project: "p", Dataset: "d"},
			Title: "d", Place: "p.d", Object: catalog.SearchHit{Kind: catalog.SearchKindDataset, Project: "p", Dataset: "d"},
		}
		project := picker.Hit{
			Key:   picker.Key{Source: picker.Catalog, Kind: catalog.SearchKindProject, Project: "p"},
			Title: "p", Place: "p", Object: catalog.SearchHit{Kind: catalog.SearchKindProject, Project: "p"},
		}
		w := pickerWindow{rows: []picker.Hit{view, query, table, shard, dataset, project}}

		if got := w.CellText(0, pickerColName).Text; got != "v" {
			t.Errorf("name = %q", got)
		}
		kind := w.CellText(0, pickerColKind)
		if kind.Text != "view" || kind.Color == objc.Nil || kind.Pill == objc.Nil {
			t.Errorf("view kind = %q, colour %v, pill %v", kind.Text, kind.Color, kind.Pill)
		}
		if got := w.CellText(0, pickerColPlace).Text; got != "p.d" {
			t.Errorf("place = %q", got)
		}
		if got := w.CellText(1, pickerColMatch).Text; got != "L4  SELECT 1" {
			t.Errorf("match = %q", got)
		}
		qKind := w.CellText(1, pickerColKind)
		if qKind.Text != "query" || qKind.Color == kind.Color || qKind.Pill == kind.Pill {
			t.Errorf("query kind = %q shares colour with view", qKind.Text)
		}
		tKind, sKind := w.CellText(2, pickerColKind), w.CellText(3, pickerColKind)
		if tKind.Color != sKind.Color || tKind.Pill != sKind.Pill {
			t.Errorf("table and shard group should share blue group")
		}
		dKind, pKind := w.CellText(4, pickerColKind), w.CellText(5, pickerColKind)
		if dKind.Color != pKind.Color || dKind.Pill != pKind.Pill {
			t.Errorf("dataset and project should share slate container group")
		}
		if got := w.CellText(9, pickerColName); got.Text != "" || got.Color != objc.Nil {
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

func TestPickerRestyleRecolorsShownPreviewAndPills(t *testing.T) {
	onMain(t, func() {
		before := appkit.SystemColor("systemRedColor")
		after := appkit.SystemColor("systemBlueColor")
		query := picker.Hit{Key: picker.Key{Source: picker.Queries}, Title: "daily", Place: "wb"}
		w := pickerWindow{
			rows:    []picker.Hit{query},
			sql:     map[app.SQLKind]objc.ID{app.SQLKeyword: before},
			preview: appkit.NewTextView(),
		}
		lightCell := w.CellText(0, pickerColKind)
		w.setPreview("h\n", "SELECT 1", true)
		w.restyle(true, map[app.SQLKind]objc.ID{app.SQLKeyword: after})
		for _, sp := range w.previewSpans()[1:] {
			if sp.Text == "SELECT" && sp.Color != after {
				t.Fatalf("SELECT kept the old colour after restyle: %+v", sp)
			}
		}
		darkCell := w.CellText(0, pickerColKind)
		if darkCell.Color == lightCell.Color || darkCell.Pill == lightCell.Pill {
			t.Errorf("kind pill did not switch colours from light to dark")
		}
	})
}

// TestPickerCellsBoldMatches checks that the result table bolds what the
// search matched in the name, place and match columns, keeps the place
// column secondary, and bolds nothing for a negated term.
func TestPickerCellsBoldMatches(t *testing.T) {
	onMain(t, func() {
		job := picker.Hit{Key: picker.Key{Source: picker.Jobs, Name: "bquxjob_beta2"}, Title: "bquxjob_beta2", Place: "synthetic · US", Field: picker.SQLField, Line: 1, Excerpt: "SELECT São FROM t"}
		w := pickerWindow{rows: []picker.Hit{job}, hl: picker.NewHighlighter(picker.Request{Prompt: "j:beta synthetic q:sao"})}

		bold := func(c appkit.CellText) []string {
			var out []string
			for _, sp := range c.Spans {
				if sp.Bold {
					out = append(out, sp.Text)
				}
			}
			return out
		}

		if got := bold(w.CellText(0, pickerColName)); len(got) != 1 || got[0] != "beta" {
			t.Errorf("name bold = %q", got)
		}
		place := w.CellText(0, pickerColPlace)
		if got := bold(place); len(got) != 1 || got[0] != "synthetic" || place.Spans[0].Color == objc.Nil {
			t.Errorf("place bold = %q, color %v", got, place.Spans[0].Color)
		}
		if got := bold(w.CellText(0, pickerColMatch)); len(got) != 1 || got[0] != "São" {
			t.Errorf("match bold = %q", got)
		}

		w.hl = picker.NewHighlighter(picker.Request{Prompt: "-beta"})
		if c := w.CellText(0, pickerColName); c.Spans != nil || c.Text != "bquxjob_beta2" {
			t.Errorf("negated term bolded %+v", c.Spans)
		}
	})
}
