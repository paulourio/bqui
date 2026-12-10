package app

import (
	"strings"

	"github.com/paulourio/bqlang/catalog"
	"google.golang.org/api/bigquery/v2"
)

// LayoutSource says where a view's partitioning and clustering come from.
// BigQuery reports neither for a view, so the catalog finds them.
type LayoutSource int

// The layout sources, from BigQuery's own metadata to a guess.
const (
	// LayoutOwn: BigQuery's metadata for the object itself (a table).
	LayoutOwn LayoutSource = iota
	// LayoutInfoSchema: the base table's INFORMATION_SCHEMA.COLUMNS, read
	// per region or from the configured snapshot.
	LayoutInfoSchema
	// LayoutBaseTable: the base table's own metadata.
	LayoutBaseTable
	// LayoutRequiredError: BigQuery's error for a query without a
	// partition filter named the column.
	LayoutRequiredError
	// LayoutInferred: dry runs suggested the column; a guess.
	LayoutInferred
)

// Phrase tells where the layout came from, for the Attr tooltip and the
// details ("" for LayoutOwn).
func (s LayoutSource) Phrase() string {
	switch s {
	case LayoutInfoSchema:
		return "from the base table's INFORMATION_SCHEMA"
	case LayoutBaseTable:
		return "from the base table"
	case LayoutRequiredError:
		return "from BigQuery's error"
	case LayoutInferred:
		return "inferred"
	default:
		return ""
	}
}

// layoutSource maps the catalog's provenance. An entry without one
// predates provenance and counts as a guess.
func layoutSource(s catalog.PartitionSource) LayoutSource {
	switch s {
	case catalog.PartitionSourceExternal:
		return LayoutInfoSchema
	case catalog.PartitionSourceBaseTable:
		return LayoutBaseTable
	case catalog.PartitionSourceRequiredError:
		return LayoutRequiredError
	default:
		return LayoutInferred
	}
}

// ViewTable is a view's tables.get reply together with the partitioning
// and clustering the catalog found for it.
type ViewTable struct {
	// Table is the reply as BigQuery sent it; previews read this one.
	Table *bigquery.Table
	// Shown is a copy of Table carrying the catalog's layout, for the
	// schema and the details.
	Shown  *bigquery.Table
	Source LayoutSource
}

// MergeViewLayout returns a copy of view t carrying the partition column
// and clustering columns in meta, the catalog's metadata for the view.
// Only columns the view has count: a partition column it lacks is
// dropped, and clustering keeps its leading columns the view has. It
// reports false, and t stays as it is, when t is not a view, already has
// a layout, or meta has none for the view's columns.
func MergeViewLayout(t *bigquery.Table, meta *catalog.TableMeta) (ViewTable, bool) {
	if t == nil || meta == nil || t.Type != "VIEW" || t.Schema == nil ||
		t.TimePartitioning != nil || t.RangePartitioning != nil || t.Clustering != nil {
		return ViewTable{}, false
	}

	cp := *t
	partitioned := setViewPartition(&cp, meta)
	cp.Clustering = viewClustering(t.Schema, meta.Clustering)

	if !partitioned && cp.Clustering == nil {
		return ViewTable{}, false
	}

	return ViewTable{Table: t, Shown: &cp, Source: layoutSource(meta.PartitionSource)}, true
}

// setViewPartition sets meta's partitioning on view copy cp when the
// view has its column, and reports whether it did.
func setViewPartition(cp *bigquery.Table, meta *catalog.TableMeta) bool {
	p := meta.EffectivePartitioning()
	if p == nil {
		return false
	}

	name, ok := topColumn(cp.Schema, p.Field)
	if !ok {
		return false
	}

	cp.RequirePartitionFilter = meta.EffectiveRequirePartitionFilter()

	if p.Kind != catalog.PartitionKindRange {
		cp.TimePartitioning = &bigquery.TimePartitioning{
			Field: name, Type: strings.ToUpper(p.Type), ExpirationMs: int64(p.ExpirationMs),
		}

		return true
	}

	cp.RangePartitioning = &bigquery.RangePartitioning{Field: name}
	if r := p.Range; r != nil {
		cp.RangePartitioning.Range = &bigquery.RangePartitioningRange{
			Start: int64(r.Start), End: int64(r.End), Interval: int64(r.Interval),
		}
	}

	return true
}

// viewClustering keeps the leading clustering columns the view has
// (nil: none): clustering only helps through its leading columns.
func viewClustering(s *bigquery.TableSchema, c *catalog.ClusteringInfo) *bigquery.Clustering {
	if c == nil {
		return nil
	}

	var fields []string

	for _, f := range c.Fields {
		name, ok := topColumn(s, f)
		if !ok {
			break
		}

		fields = append(fields, name)
	}

	if len(fields) == 0 {
		return nil
	}

	return &bigquery.Clustering{Fields: fields}
}

// topColumn finds a top-level column by name, ignoring case, and
// returns the view's spelling.
func topColumn(s *bigquery.TableSchema, name string) (string, bool) {
	if name == "" {
		return "", false
	}

	for _, f := range s.Fields {
		if f != nil && strings.EqualFold(f.Name, name) {
			return f.Name, true
		}
	}

	return "", false
}

// SchemaTree is the view's schema with the catalog's partitioning and
// clustering marked, each mark naming its source.
func (v ViewTable) SchemaTree() []SchemaField {
	fields := SchemaTree(v.Shown)
	setLayoutSource(fields, v.Source)

	return fields
}

func setLayoutSource(fields []SchemaField, src LayoutSource) {
	for i := range fields {
		if fields[i].Partition || fields[i].ClusterRank > 0 {
			fields[i].Source = src
		}

		setLayoutSource(fields[i].Children, src)
	}
}

// ViewSections are the view's details, its partitioning and clustering
// included, with a row naming where they came from.
func (f Formatter) ViewSections(v ViewTable) []Section {
	sections := f.TableSections(v.Shown)

	for i := range sections {
		if s := v.Source.Phrase(); s != "" && sections[i].Title == partitionTitle {
			sections[i].add("Source", strings.ToUpper(s[:1])+s[1:])
		}
	}

	return sections
}
