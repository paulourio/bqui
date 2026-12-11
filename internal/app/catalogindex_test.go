package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
)

// The copy of INFORMATION_SCHEMA.COLUMNS reaches bqls' options as bqlang's
// external_information_schema_columns_id and _partition.
func TestCatalogIndexColumnsCopy(t *testing.T) {
	ui := map[string]any{"catalog": map[string]any{
		"information_schema_columns_table":     " meta-proj.metadata.columns ",
		"information_schema_columns_partition": "updated_at",
	}}

	c, warnings := CatalogIndexSettings(ui)
	if c.ColumnsTable != "meta-proj.metadata.columns" || c.ColumnsPartition != "updated_at" || len(warnings) != 0 {
		t.Fatalf("got %+v, warnings %v", c, warnings)
	}

	o := bqconfig.DefaultLSPOptions()
	c.ApplyLSP(o)

	if o.ExternalInfoSchemaColumnsID != "meta-proj.metadata.columns" || o.ExternalInfoSchemaColumnsPartition != "updated_at" {
		t.Fatalf("LSP options: id %q, partition %q", o.ExternalInfoSchemaColumnsID, o.ExternalInfoSchemaColumnsPartition)
	}

	if err := o.Validate(); err != nil {
		t.Fatalf("bqlang rejects the options bqui accepted: %v", err)
	}
}

// The copy of INFORMATION_SCHEMA.PARTITIONS reaches the options as
// bqlang's external_information_schema_partitions_id, and the Partitions
// tab reads it from there; a value bqlang would reject keeps the default
// (off) and warns. The copy has no partition column setting any more: the
// retired key is read without a warning and changes nothing.
func TestCatalogIndexPartitionsCopy(t *testing.T) {
	c, warnings := CatalogIndexSettings(map[string]any{"catalog": map[string]any{
		"information_schema_partitions_table": " meta-proj.metadata.partitions ",
	}})
	if c.PartitionsTable != "meta-proj.metadata.partitions" || len(warnings) != 0 {
		t.Fatalf("got %+v, warnings %v", c, warnings)
	}

	o := bqconfig.DefaultLSPOptions()
	c.ApplyLSP(o)

	if got := PartitionSnapshotOf(o); got != (PartitionSnapshot{ID: "meta-proj.metadata.partitions"}) ||
		o.ExternalInfoSchemaPartitionsPartition != "" {
		t.Fatalf("snapshot = %+v, partition option %q", got, o.ExternalInfoSchemaPartitionsPartition)
	}

	if err := o.Validate(); err != nil {
		t.Fatalf("bqlang rejects the options bqui accepted: %v", err)
	}

	c, warnings = CatalogIndexSettings(map[string]any{"catalog": map[string]any{
		"information_schema_partitions_table": "p.d.partitions'; DROP", "information_schema_partitions_partition": "updated_at",
	}})
	if len(warnings) != 1 || c.PartitionsTable != "" ||
		strings.Contains(strings.Join(warnings, "\n"), "information_schema_partitions_partition") {
		t.Errorf("invalid and removed values: %+v, warnings %v", c, warnings)
	}
}

// Values bqlang would reject keep the default (off) and warn; the controls
// beside them are accepted.
func TestCatalogIndexColumnsCopyInvalid(t *testing.T) {
	for _, tc := range []struct {
		table, partition string
		bad              int
	}{
		{"p.d.columns", "updated_at", 0},
		{"p.d.columns'; DROP", "updated_at", 1},
		{"p.d.columns", "updated at", 1},
		{"p.d.columns", "dt$1", 0},
	} {
		c, warnings := CatalogIndexSettings(map[string]any{"catalog": map[string]any{
			"information_schema_columns_table": tc.table, "information_schema_columns_partition": tc.partition,
		}})
		if len(warnings) != tc.bad {
			t.Errorf("%q, %q: warnings %v, want %d", tc.table, tc.partition, warnings, tc.bad)
		}

		if tc.bad > 0 && c.ColumnsTable != "" && c.ColumnsPartition != "" {
			t.Errorf("%q, %q: an invalid value must keep its default: %+v", tc.table, tc.partition, c)
		}
	}
}

func TestCatalogIndexSettingsDefaults(t *testing.T) {
	c, warnings := CatalogIndexSettings(nil)
	if !c.On || c.InformationSchema || len(c.ExcludeProjects) != 0 || len(warnings) != 0 {
		t.Fatalf("defaults: %+v, warnings %v", c, warnings)
	}
}

func TestCatalogIndexSettingsRead(t *testing.T) {
	ui := map[string]any{"catalog": map[string]any{
		"index": false, "information_schema": true, "exclude_projects": []any{"*-dev", " corp-sandbox "},
		"information_schema_locations": []any{"us", "europe-west2", "US"},
	}}

	c, warnings := CatalogIndexSettings(ui)
	want := CatalogIndex{
		On: false, InformationSchema: true, Locations: []string{"us", "europe-west2"},
		ExcludeProjects: []string{"*-dev", "corp-sandbox"},
	}

	if !reflect.DeepEqual(c, want) || len(warnings) != 0 {
		t.Fatalf("got %+v, warnings %v; want %+v", c, warnings, want)
	}
}

func TestCatalogIndexSettingsInvalidKeepsDefault(t *testing.T) {
	ui := map[string]any{"catalog": map[string]any{"index": "yes", "exclude_projects": []any{"[bad"}}}

	c, warnings := CatalogIndexSettings(ui)
	if !c.On || len(c.ExcludeProjects) != 0 {
		t.Fatalf("invalid values must keep the defaults: %+v", c)
	}

	if len(warnings) != 2 {
		t.Fatalf("want 2 warnings, got %v", warnings)
	}
}

// The exclude list is bounded: 256 patterns pass, 257 keep the default
// and warn with the limit.
func TestCatalogIndexExcludeBound(t *testing.T) {
	list := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = "p-" + strings.Repeat("x", i%7)
		}

		return out
	}

	c, warnings := CatalogIndexSettings(map[string]any{"catalog": map[string]any{"exclude_projects": list(256)}})
	if len(c.ExcludeProjects) != 256 || len(warnings) != 0 {
		t.Fatalf("256 patterns: got %d, warnings %v", len(c.ExcludeProjects), warnings)
	}

	c, warnings = CatalogIndexSettings(map[string]any{"catalog": map[string]any{"exclude_projects": list(257)}})
	if len(c.ExcludeProjects) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "256") {
		t.Fatalf("257 patterns: got %d, warnings %v", len(c.ExcludeProjects), warnings)
	}
}

// Locations are multi-regions or regions by name: a bad name keeps the
// default (no locations) and warns.
func TestCatalogIndexLocations(t *testing.T) {
	for _, bad := range []any{"moon", "Mars 1", ""} {
		c, warnings := CatalogIndexSettings(map[string]any{"catalog": map[string]any{"information_schema_locations": []any{"US", bad}}})
		if len(c.Locations) != 0 || len(warnings) != 1 {
			t.Errorf("location %v: got %v, warnings %v", bad, c.Locations, warnings)
		}
	}

	c, warnings := CatalogIndexSettings(map[string]any{"catalog": map[string]any{"information_schema_locations": []any{"US", "us-central1"}}})
	if !reflect.DeepEqual(c.Locations, []string{"US", "us-central1"}) || len(warnings) != 0 {
		t.Errorf("valid locations: got %v, warnings %v", c.Locations, warnings)
	}

	c, warnings = CatalogIndexSettings(map[string]any{"catalog": map[string]any{"information_schema_locations": []any{"US"}}})
	if !reflect.DeepEqual(c.Locations, []string{"US"}) || len(warnings) != 0 {
		t.Errorf("single multi-region: got %v, warnings %v", c.Locations, warnings)
	}

	long := make([]any, 17)
	for i := range long {
		long[i] = "us-central1"
	}

	c, warnings = CatalogIndexSettings(map[string]any{"catalog": map[string]any{"information_schema_locations": long}})
	if len(c.Locations) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "16") {
		t.Errorf("17 entries: got %v, warnings %v", c.Locations, warnings)
	}
}

func TestCatalogIndexConfig(t *testing.T) {
	cfg := CatalogIndexConfig(CatalogIndexInput{
		Settings: CatalogIndex{
			On: true, InformationSchema: true, ExcludeProjects: []string{"*-dev"}, Locations: []string{"US", "europe-west2"},
		},
		Billing:  "bill",
		Location: "US",
		Pinned:   []string{"a", "bill", "b"},
		Starred:  []string{"a.sales", "broken", "b.", "b.events"},
		Labels:   true,
	})

	if !cfg.Enabled || !cfg.UseInformationSchema || cfg.BillingProject != "bill" || cfg.Location != "US" {
		t.Fatalf("switches: %+v", cfg)
	}

	if want := []string{"bill", "a", "b"}; !reflect.DeepEqual(cfg.PriorityProjects, want) {
		t.Fatalf("priority projects %v, want %v", cfg.PriorityProjects, want)
	}

	wantDS := []catalog.DatasetRef{{Project: "a", Dataset: "sales"}, {Project: "b", Dataset: "events"}}
	if !reflect.DeepEqual(cfg.PriorityDatasets, wantDS) {
		t.Fatalf("priority datasets %v, want %v", cfg.PriorityDatasets, wantDS)
	}

	// The COLUMNS load reads only the locations the user chose.
	if want := []string{"US", "europe-west2"}; !reflect.DeepEqual(cfg.InfoSchemaLocations, want) {
		t.Fatalf("INFORMATION_SCHEMA locations %v, want %v", cfg.InfoSchemaLocations, want)
	}

	if !reflect.DeepEqual(cfg.ExcludeProjects, []string{"*-dev"}) || cfg.InfoSchemaLabels[LabelRunBy] != RunByBqui {
		t.Fatalf("exclude %v, labels %v", cfg.ExcludeProjects, cfg.InfoSchemaLabels)
	}

	def := catalog.DefaultIndexConfig()
	if cfg.MaxIndexedProjects != def.MaxIndexedProjects || cfg.MaxRequestsPerSecond != def.MaxRequestsPerSecond {
		t.Fatalf("bounds must keep bqlang's defaults: %+v", cfg)
	}
}

func TestCatalogIndexConfigOffAndUnlabeled(t *testing.T) {
	cfg := CatalogIndexConfig(CatalogIndexInput{})
	if cfg.Enabled || cfg.InfoSchemaLabels != nil || len(cfg.PriorityProjects) != 0 || cfg.InfoSchemaLocations != nil {
		t.Fatalf("empty input: %+v", cfg)
	}
}
