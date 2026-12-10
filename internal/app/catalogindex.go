package app

import (
	"slices"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/settings"
)

// CatalogIndex is [ui.catalog] from the user file: whether the catalog
// index runs and what it may do.
type CatalogIndex struct {
	On                bool     // index
	InformationSchema bool     // information_schema
	Locations         []string // information_schema_locations: the locations INFORMATION_SCHEMA is read in ("" list: the datasets' own)
	ExcludeProjects   []string // exclude_projects
	ColumnsTable      string   // information_schema_columns_table: a copy of INFORMATION_SCHEMA.COLUMNS ("": none)
	ColumnsPartition  string   // information_schema_columns_partition: that copy's partition column
	// PartitionsTable (information_schema_partitions_table) is a copy of
	// INFORMATION_SCHEMA.PARTITIONS ("": none), PartitionsPartition
	// (information_schema_partitions_partition) its partition column.
	PartitionsTable     string
	PartitionsPartition string
}

// CatalogIndexSettings reads [ui.catalog] from the user file's [ui]
// table. Missing keys take their defaults (index on, INFORMATION_SCHEMA
// off, nothing excluded); an invalid value keeps the default and returns
// a warning, as does an unknown key.
func CatalogIndexSettings(ui map[string]any) (CatalogIndex, []string) {
	values, warnings := settings.ReadUI(ui, "catalog")

	var c CatalogIndex
	c.On, _ = values["index"].(bool)
	c.InformationSchema, _ = values["information_schema"].(bool)
	c.Locations, _ = values["information_schema_locations"].([]string)
	c.ExcludeProjects, _ = values["exclude_projects"].([]string)
	c.ColumnsTable, _ = values["information_schema_columns_table"].(string)
	c.ColumnsPartition, _ = values["information_schema_columns_partition"].(string)
	c.PartitionsTable, _ = values["information_schema_partitions_table"].(string)
	c.PartitionsPartition, _ = values["information_schema_partitions_partition"].(string)

	return c, warnings
}

// ApplyLSP sets the editor options [ui.catalog] carries: the copy of
// INFORMATION_SCHEMA.COLUMNS bqlang reads partitioning and clustering from
// (external_information_schema_columns_id and _partition), and the copy
// of INFORMATION_SCHEMA.PARTITIONS the Partitions tab reads
// (external_information_schema_partitions_id and _partition). The
// COLUMNS pair is part of bqls' catalog store key, so every store bqui
// makes and every editor's bqls must get the same values; bqlang does
// not read the PARTITIONS pair.
func (c CatalogIndex) ApplyLSP(o *bqconfig.LSPOptions) {
	o.ExternalInfoSchemaColumnsID = c.ColumnsTable
	o.ExternalInfoSchemaColumnsPartition = c.ColumnsPartition
	o.ExternalInfoSchemaPartitionsID = c.PartitionsTable
	o.ExternalInfoSchemaPartitionsPartition = c.PartitionsPartition
}

// PartitionSnapshotOf is the copy of INFORMATION_SCHEMA.PARTITIONS o
// names.
func PartitionSnapshotOf(o *bqconfig.LSPOptions) PartitionSnapshot {
	if o == nil {
		return PartitionSnapshot{}
	}

	return PartitionSnapshot{ID: o.ExternalInfoSchemaPartitionsID, Partition: o.ExternalInfoSchemaPartitionsPartition}
}

// CatalogIndexInput is what the catalog index configuration follows:
// the user file and the app's saved choices.
type CatalogIndexInput struct {
	Settings CatalogIndex
	Billing  string   // billing project: runs INFORMATION_SCHEMA jobs
	Location string   // query location ("" indexes every location)
	Pinned   []string // explorer projects, in order
	Starred  []string // starred datasets, "project.dataset"
	Labels   bool     // [ui.labels] automatic: label INFORMATION_SCHEMA jobs
}

// CatalogIndexConfig turns in into bqlang's index configuration. The
// billing project comes first among the priority projects, then the
// pinned ones, without repeats; starred datasets are hot. Everything
// else keeps bqlang's defaults (250 projects, 30 days kept, 2 workers at
// 3 list calls a second).
func CatalogIndexConfig(in CatalogIndexInput) catalog.IndexConfig {
	cfg := catalog.DefaultIndexConfig()
	cfg.Enabled = in.Settings.On
	cfg.UseInformationSchema = in.Settings.InformationSchema
	// The COLUMNS load reads the same locations as the TABLES refresh;
	// without them it reads every location of every indexed project.
	cfg.InfoSchemaLocations = slices.Clone(in.Settings.Locations)
	cfg.ExcludeProjects = slices.Clone(in.Settings.ExcludeProjects)
	cfg.BillingProject = in.Billing
	cfg.Location = in.Location

	for _, p := range append([]string{in.Billing}, in.Pinned...) {
		if p != "" && !slices.Contains(cfg.PriorityProjects, p) {
			cfg.PriorityProjects = append(cfg.PriorityProjects, p)
		}
	}

	for _, s := range in.Starred {
		project, dataset, ok := strings.Cut(s, ".")
		if ok && project != "" && dataset != "" {
			cfg.PriorityDatasets = append(cfg.PriorityDatasets, catalog.DatasetRef{Project: project, Dataset: dataset})
		}
	}

	if in.Labels {
		cfg.InfoSchemaLabels = map[string]string{LabelRunBy: RunByBqui}
	}

	return cfg
}
