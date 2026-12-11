package picker

import (
	"testing"

	"github.com/paulourio/bqlang/catalog"
)

func TestCatalogCellsNameKindAndPlace(t *testing.T) {
	cases := []struct {
		name string
		obj  catalog.SearchHit
		kind string
		cue  Cue
	}{
		{"table", catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "t"}, "table", CueTable},
		{"view", catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "v", TableType: catalog.TableTypeView}, "view", CueView},
		{"materialized", catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "m", TableType: catalog.TableTypeMaterializedView}, "materialized view", CueView},
		{"external", catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "e", TableType: catalog.TableTypeExternal}, "external", CueExternal},
		{"shard", catalog.SearchHit{Kind: catalog.SearchKindShardGroup, Project: "p", Dataset: "d", Name: "events_"}, "shard group", CueShardGroup},
		{"model", catalog.SearchHit{Kind: catalog.SearchKindModel, Project: "p", Dataset: "d", Name: "m"}, "model", CueModel},
		{"routine", catalog.SearchHit{Kind: catalog.SearchKindRoutine, Project: "p", Dataset: "d", Name: "f"}, "routine", CueRoutine},
		{"dataset", catalog.SearchHit{Kind: catalog.SearchKindDataset, Project: "p", Dataset: "d"}, "dataset", CueDataset},
		{"project", catalog.SearchHit{Kind: catalog.SearchKindProject, Project: "p"}, "project", CueProject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := catalogHit(tc.obj).Cells()
			if c.Kind != tc.kind || c.Cue != tc.cue {
				t.Fatalf("kind = %q cue %d, want %q cue %d", c.Kind, c.Cue, tc.kind, tc.cue)
			}
			if c.Name != tc.obj.Name {
				t.Errorf("name = %q, want %q", c.Name, tc.obj.Name)
			}
		})
	}
	dataset := catalogHit(catalog.SearchHit{Kind: catalog.SearchKindDataset, Project: "p", Dataset: "d"})
	if got := dataset.Cells().Place; got != "p.d" {
		t.Errorf("dataset place = %q, want p.d", got)
	}
	project := catalogHit(catalog.SearchHit{Kind: catalog.SearchKindProject, Project: "p"})
	if got := project.Cells().Place; got != "p" {
		t.Errorf("project place = %q, want p", got)
	}
}

func TestMatchCells(t *testing.T) {
	sql := Hit{Key: Key{Source: Queries}, Title: "q", Place: "wb", Field: SQLField, Line: 3, Excerpt: "  SELECT x  "}
	if got := sql.Cells().Match; got != "L3  SELECT x" {
		t.Errorf("sql match = %q", got)
	}
	noLine := Hit{Key: Key{Source: Queries}, Field: SQLField, Excerpt: "SELECT y"}
	if got := noLine.Cells().Match; got != "SELECT y" {
		t.Errorf("sql match without line = %q", got)
	}
	meta := Hit{Key: Key{Source: Catalog, Kind: catalog.SearchKindTable}, Field: MetadataField, Excerpt: " owner: ops "}
	if got := meta.Cells().Match; got != "owner: ops" {
		t.Errorf("metadata match = %q", got)
	}
	name := Hit{Key: Key{Source: Queries}, Title: "q", Field: NameField, Excerpt: "ignored"}
	if got := name.Cells().Match; got != "" {
		t.Errorf("name match = %q, want none", got)
	}
}

func TestSQLBody(t *testing.T) {
	cases := []struct {
		name string
		hit  Hit
		want bool
	}{
		{"query body", Hit{Key: Key{Source: Queries}, Field: NameField}, true},
		{"query sql match", Hit{Key: Key{Source: Queries}, Field: SQLField}, true},
		{"query metadata", Hit{Key: Key{Source: Queries}, Field: MetadataField}, false},
		{"snapshot body", Hit{Key: Key{Source: Snapshots}, Field: SQLField}, true},
		{"job body", Hit{Key: Key{Source: Jobs}, Field: NameField}, true},
		{"job metadata", Hit{Key: Key{Source: Jobs}, Field: MetadataField}, false},
		{"catalog summary", Hit{Key: Key{Source: Catalog, Kind: catalog.SearchKindTable}}, false},
	}
	for _, tc := range cases {
		if got := tc.hit.SQLBody(); got != tc.want {
			t.Errorf("%s: SQLBody() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestKindLabelsListEveryKind keeps KindLabels in step with the labels the
// kind column shows, which size that column.
func TestKindLabelsListEveryKind(t *testing.T) {
	hits := []Hit{{Key: Key{Source: Queries}}, {Key: Key{Source: Jobs}}, {Key: Key{Source: Snapshots}}}
	for _, k := range []catalog.SearchObjectKind{
		catalog.SearchKindProject, catalog.SearchKindDataset, catalog.SearchKindModel,
		catalog.SearchKindRoutine, catalog.SearchKindShardGroup, catalog.SearchKindTable,
	} {
		hits = append(hits, Hit{Key: Key{Source: Catalog}, Object: catalog.SearchHit{Kind: k}})
	}
	for _, tt := range []catalog.TableType{
		catalog.TableTypeTable, catalog.TableTypeView, catalog.TableTypeMaterializedView,
		catalog.TableTypeExternal, catalog.TableTypeSnapshot, catalog.TableTypeClone, "",
	} {
		hits = append(hits, Hit{Key: Key{Source: Catalog}, Object: catalog.SearchHit{Kind: catalog.SearchKindTable, TableType: tt}})
	}
	shown := map[string]bool{}
	for _, h := range hits {
		shown[h.Cells().Kind] = true
	}
	listed := map[string]bool{}
	for _, l := range KindLabels() {
		listed[l] = true
	}
	for l := range shown {
		if !listed[l] {
			t.Errorf("kind %q is shown but not in KindLabels", l)
		}
	}
	for l := range listed {
		if !shown[l] {
			t.Errorf("KindLabels lists %q, which no hit shows", l)
		}
	}
}
