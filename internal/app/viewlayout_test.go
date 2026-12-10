package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// layoutView is a view as tables.get returns it: a schema, no layout.
func layoutView() *bigquery.Table {
	return &bigquery.Table{
		Type: "VIEW",
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "Event_Date", Type: "DATE"},
			{Name: "user_id", Type: "STRING"},
			{Name: "country", Type: "STRING"},
			{Name: "payload", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{{Name: "event_date", Type: "DATE"}}},
		}},
	}
}

func timeMeta(src catalog.PartitionSource, field, typ string, cluster ...string) *catalog.TableMeta {
	m := &catalog.TableMeta{Type: catalog.TableTypeView, PartitionSource: src, PartitionProbed: true}
	if field != "" {
		m.TimePartitioning = &catalog.TimePartitioning{Field: field, Type: typ}
	}

	if len(cluster) > 0 {
		m.Clustering = &catalog.ClusteringInfo{Fields: cluster}
	}

	return m
}

// marks renders the schema's marked fields as name=attr[source].
func marks(fields []SchemaField) []string {
	var out []string

	for _, f := range fields {
		if a := f.Attr(); a != "" {
			out = append(out, f.Name+"="+a+"["+f.Source.Phrase()+"]")
		}

		for _, c := range marks(f.Children) {
			out = append(out, f.Name+"."+c)
		}
	}

	return out
}

func TestMergeViewLayout(t *testing.T) {
	rangeMeta := &catalog.TableMeta{
		Type: catalog.TableTypeView, PartitionSource: catalog.PartitionSourceBaseTable,
		RangePartitioning: &catalog.RangePartitioning{
			Field: "user_id", Range: &catalog.IntRange{Start: 0, End: 100, Interval: 10},
		},
	}

	cases := []struct {
		name   string
		meta   *catalog.TableMeta
		ok     bool
		marks  []string
		detail string // the details' Source row
	}{
		{
			name:   "information schema, partition and clustering",
			meta:   timeMeta(catalog.PartitionSourceExternal, "event_date", "day", "user_id", "country"),
			ok:     true,
			marks:  []string{"Event_Date=P[from the base table's INFORMATION_SCHEMA]", "user_id=C1[from the base table's INFORMATION_SCHEMA]", "country=C2[from the base table's INFORMATION_SCHEMA]"},
			detail: "From the base table's INFORMATION_SCHEMA",
		},
		{
			name:   "base table, range",
			meta:   rangeMeta,
			ok:     true,
			marks:  []string{"user_id=P[from the base table]"},
			detail: "From the base table",
		},
		{
			name:   "BigQuery's error",
			meta:   timeMeta(catalog.PartitionSourceRequiredError, "event_date", "DAY"),
			ok:     true,
			marks:  []string{"Event_Date=P[from BigQuery's error]"},
			detail: "From BigQuery's error",
		},
		{
			name:   "heuristic guess",
			meta:   timeMeta(catalog.PartitionSourceHeuristic, "event_date", ""),
			ok:     true,
			marks:  []string{"Event_Date=P[inferred]"},
			detail: "Inferred",
		},
		{
			name:   "no provenance counts as a guess",
			meta:   timeMeta(catalog.PartitionSourceUnknown, "event_date", "DAY"),
			ok:     true,
			marks:  []string{"Event_Date=P[inferred]"},
			detail: "Inferred",
		},
		{
			name:   "partition column the view lacks, clustering kept",
			meta:   timeMeta(catalog.PartitionSourceExternal, "ingest_day", "DAY", "country"),
			ok:     true,
			marks:  []string{"country=C1[from the base table's INFORMATION_SCHEMA]"},
			detail: "From the base table's INFORMATION_SCHEMA",
		},
		{
			name:   "clustering keeps its leading columns the view has",
			meta:   timeMeta(catalog.PartitionSourceExternal, "", "", "user_id", "hidden", "country"),
			ok:     true,
			marks:  []string{"user_id=C1[from the base table's INFORMATION_SCHEMA]"},
			detail: "From the base table's INFORMATION_SCHEMA",
		},
		{
			name: "nothing the view has",
			meta: timeMeta(catalog.PartitionSourceExternal, "ingest_day", "DAY", "hidden", "country"),
		},
		{name: "no partitioning found", meta: timeMeta(catalog.PartitionSourceHeuristic, "", "")},
		{name: "no answer"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := layoutView()

			got, ok := MergeViewLayout(view, tc.meta)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}

			if view.TimePartitioning != nil || view.RangePartitioning != nil || view.Clustering != nil ||
				view.RequirePartitionFilter {
				t.Error("the reply changed; the merge must copy it")
			}

			if !ok {
				return
			}

			if got.Table != view {
				t.Error("Table is not the reply previews read")
			}

			if m := marks(got.SchemaTree()); !slices.Equal(m, tc.marks) {
				t.Errorf("marks = %q, want %q", m, tc.marks)
			}

			var source string

			for _, s := range (Formatter{}).ViewSections(got) {
				for _, r := range s.Rows {
					if s.Title == partitionTitle && r.Key == "Source" {
						source = r.Value
					}
				}
			}

			if source != tc.detail {
				t.Errorf("details Source = %q, want %q", source, tc.detail)
			}
		})
	}
}

// The tooltip names the source after each layout mark, and only there.
func TestViewLayoutAttrDetail(t *testing.T) {
	view := layoutView()
	view.Schema.Fields[1].Mode = "REQUIRED"

	got, ok := MergeViewLayout(view, timeMeta(catalog.PartitionSourceExternal, "event_date", "DAY", "user_id"))
	if !ok {
		t.Fatal("no layout")
	}

	fields := got.SchemaTree()
	want := map[string]string{
		"Event_Date": "P: partitioning column (DAY), from the base table's INFORMATION_SCHEMA",
		"user_id":    "R: REQUIRED\nC1: clustering column 1 of 1, from the base table's INFORMATION_SCHEMA",
		"country":    "",
	}

	for _, f := range fields {
		if w, ok := want[f.Name]; ok && f.AttrDetail() != w {
			t.Errorf("%s AttrDetail = %q, want %q", f.Name, f.AttrDetail(), w)
		}
	}

	// The details show the partitioning BigQuery left out.
	var rows []string

	for _, s := range (Formatter{}).ViewSections(got) {
		if s.Title == partitionTitle {
			for _, r := range s.Rows {
				rows = append(rows, r.Key+": "+r.Value)
			}
		}
	}

	if j := strings.Join(rows, "; "); !strings.Contains(j, "Partitioned on field: Event_Date") ||
		!strings.Contains(j, "Clustered by: user_id") {
		t.Errorf("partition section = %q", j)
	}
}

// A table's own marks name no source, and the merge leaves tables and
// views that already carry a layout alone.
func TestMergeViewLayoutLeavesOthers(t *testing.T) {
	meta := timeMeta(catalog.PartitionSourceExternal, "event_date", "DAY")

	table := layoutView()
	table.Type = "TABLE"
	table.TimePartitioning = &bigquery.TimePartitioning{Field: "Event_Date", Type: "DAY"}

	if _, ok := MergeViewLayout(table, meta); ok {
		t.Error("merged into a table")
	}

	if d := SchemaTree(table)[0].AttrDetail(); d != "P: partitioning column (DAY)" {
		t.Errorf("table AttrDetail = %q", d)
	}

	mv := layoutView()
	mv.Type = "MATERIALIZED_VIEW"

	if _, ok := MergeViewLayout(mv, meta); ok {
		t.Error("merged into a materialized view, which BigQuery describes itself")
	}

	if _, ok := MergeViewLayout(nil, meta); ok {
		t.Error("merged into nil")
	}
}

// Through the real store: a view whose partitioning the catalog knows
// comes back with its provenance; one it has not resolved, an unknown
// view and a missing store give no answer, without waiting out the bound.
func TestCatalogViewLayout(t *testing.T) {
	t.Parallel()

	opts := bqconfig.DefaultLSPOptions()
	opts.BigQueryAPIEnabled = false
	opts.CacheDir = t.TempDir()

	st, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cols := []catalog.ColumnMeta{{Name: "event_date", Type: "DATE"}, {Name: "user_id", Type: "STRING"}}

	st.PutTable(&catalog.TableMeta{
		Ref:  catalog.TableRef{Project: "shop", Dataset: "auth", Table: "v_known"},
		Type: catalog.TableTypeView, Schema: cols, PartitionProbed: true,
		PartitionSource:  catalog.PartitionSourceExternal,
		TimePartitioning: &catalog.TimePartitioning{Field: "event_date", Type: "DAY"},
		Clustering:       &catalog.ClusteringInfo{Fields: []string{"user_id"}},
	})
	st.PutTable(&catalog.TableMeta{
		Ref: catalog.TableRef{Project: "shop", Dataset: "auth", Table: "v_open"}, Type: catalog.TableTypeView, Schema: cols,
	})

	runner := func(st *catalog.Store) *Runner {
		return NewRunner(RunnerOptions{
			Partitions: CatalogPartitions(func() *catalog.Store { return st }), SpillDir: t.TempDir(),
			Post: func(fn func()) { fn() },
		})
	}

	view := func(name string) (bq.TableRef, *bigquery.Table) {
		v := layoutView()
		v.Schema.Fields = v.Schema.Fields[:2]

		return bq.TableRef{Project: "shop", Dataset: "auth", Table: name}, v
	}

	start := time.Now()
	rn := runner(st)
	ref, v := view("v_known")

	got, ok := rn.ViewLayout(context.Background(), ref, v)
	if !ok {
		t.Fatal("no layout for the resolved view")
	}

	if m := marks(got.SchemaTree()); !slices.Equal(m, []string{
		"Event_Date=P[from the base table's INFORMATION_SCHEMA]", "user_id=C1[from the base table's INFORMATION_SCHEMA]",
	}) {
		t.Errorf("marks = %q", m)
	}

	for _, name := range []string{"v_open", "v_missing"} {
		other, ov := view(name)
		if _, ok := rn.ViewLayout(context.Background(), other, ov); ok {
			t.Errorf("%s: a layout without an answer", name)
		}
	}

	if _, ok := runner(nil).ViewLayout(context.Background(), ref, v); ok {
		t.Error("a layout without a store")
	}

	if d := time.Since(start); d > PartitionSearchTimeout/3 {
		t.Errorf("took %v: unanswerable views waited out the bound", d)
	}
}
