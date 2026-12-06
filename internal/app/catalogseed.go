package app

import (
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
)

// CatalogSeed receives what the explorer lists and opens, so the catalog
// index starts from what the user already loaded instead of listing it
// again. Its methods may be called from any goroutine.
type CatalogSeed interface {
	PutDatasetList(project string, datasets []catalog.DatasetSummary)
	PutTableList(project, dataset string, tables []catalog.TableSummary)
	RecordDatasetHit(project, dataset string)
}

// seedDatasets gives seed a project's dataset list. A list cut at
// maxListedObjects is left out: the index lists such a project itself,
// page by page, instead of taking the cut list for the whole.
func seedDatasets(seed CatalogSeed, project string, sets []bq.Dataset) {
	if seed == nil || len(sets) >= maxListedObjects {
		return
	}

	out := make([]catalog.DatasetSummary, len(sets))
	for i, d := range sets {
		out[i] = catalog.DatasetSummary{
			Ref:          catalog.DatasetRef{Project: project, Dataset: d.Ref.Dataset},
			FriendlyName: d.FriendlyName,
			Location:     d.Location,
		}
	}

	seed.PutDatasetList(project, out)
}

// seedTables gives seed a dataset's table list (a cut list is left out,
// as in seedDatasets) and records the dataset as used: the user opened
// it.
func seedTables(seed CatalogSeed, ds bq.DatasetRef, tables []bq.TableEntry) {
	if seed == nil {
		return
	}

	seed.RecordDatasetHit(ds.Project, ds.Dataset)

	if len(tables) >= maxListedObjects {
		return
	}

	out := make([]catalog.TableSummary, len(tables))
	for i, t := range tables {
		out[i] = catalog.TableSummary{
			Ref:  catalog.TableRef{Project: t.Ref.Project, Dataset: t.Ref.Dataset, Table: t.Ref.Table},
			Type: catalog.TableType(t.Type),
		}

		if t.CreationTime > 0 {
			out[i].CreationTime = time.UnixMilli(t.CreationTime)
		}
	}

	seed.PutTableList(ds.Project, ds.Dataset, out)
}
