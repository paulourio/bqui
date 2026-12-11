package picker

import (
	"strconv"
	"strings"

	"github.com/paulourio/bqlang/catalog"
)

// Cue picks the colour of a result's kind label, so the kinds tell apart at
// a glance.
type Cue uint8

// The kinds a result can have. Table covers plain tables and clones.
const (
	CueTable Cue = iota
	CueView
	CueExternal
	CueDataset
	CueModel
	CueRoutine
	CueShardGroup
	CueProject
	CueQuery
	CueJob
	CueSnapshot
)

// Cells is the text of one result row: its name, kind, place and the part of
// it that matched.
type Cells struct {
	Name, Kind, Place, Match string
	Cue                      Cue
}

// Cells returns the text of each column of the row. The match is the SQL
// line and excerpt, or the metadata excerpt; a name match has none.
func (h Hit) Cells() Cells {
	c := Cells{Name: h.Title, Place: h.Place}
	c.Kind, c.Cue = h.kind()
	switch h.Field {
	case SQLField:
		c.Match = strings.TrimSpace(h.Excerpt)
		if h.Line > 0 {
			c.Match = "L" + strconv.Itoa(h.Line) + "  " + c.Match
		}
	case MetadataField:
		c.Match = strings.TrimSpace(h.Excerpt)
	case NameField:
		// A name match has no excerpt to show.
	}
	return c
}

// SQLBody reports whether the preview's body is SQL text, which the preview
// colors. Metadata excerpts and catalog summaries are not SQL.
func (h Hit) SQLBody() bool {
	sqlSource := h.Key.Source == Queries || h.Key.Source == Snapshots || h.Key.Source == Jobs
	return sqlSource && h.Field != MetadataField
}

// KindLabels lists every label the kind column can show, so the column can
// be as narrow as its longest one.
func KindLabels() []string {
	return []string{
		"query", "job", "snapshot", "project", "dataset", "model", "routine", "shard group",
		"view", "materialized view", "external", "table snapshot", "clone", "table",
	}
}

func (h Hit) kind() (string, Cue) {
	switch h.Key.Source {
	case Queries:
		return "query", CueQuery
	case Jobs:
		return "job", CueJob
	case Snapshots:
		return "snapshot", CueSnapshot
	case Catalog:
		return catalogKind(h.Object)
	case AllSources, DefaultSources:
		// Masks of sources, never the source of a hit.
		return "", CueTable
	}
	return "", CueTable
}

func catalogKind(obj catalog.SearchHit) (string, Cue) {
	switch obj.Kind {
	case catalog.SearchKindProject:
		return "project", CueProject
	case catalog.SearchKindDataset:
		return "dataset", CueDataset
	case catalog.SearchKindModel:
		return "model", CueModel
	case catalog.SearchKindRoutine:
		return "routine", CueRoutine
	case catalog.SearchKindShardGroup:
		return "shard group", CueShardGroup
	case catalog.SearchKindTable:
		return tableKind(obj.TableType)
	}
	return tableKind(obj.TableType)
}

func tableKind(t catalog.TableType) (string, Cue) {
	switch t {
	case catalog.TableTypeView:
		return "view", CueView
	case catalog.TableTypeMaterializedView:
		return "materialized view", CueView
	case catalog.TableTypeExternal:
		return "external", CueExternal
	case catalog.TableTypeSnapshot:
		return "table snapshot", CueSnapshot
	case catalog.TableTypeClone:
		return "clone", CueTable
	case catalog.TableTypeTable:
		return "table", CueTable
	}
	return "table", CueTable
}
