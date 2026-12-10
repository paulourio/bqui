package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
)

// PartitionSearchTimeout bounds finding where a view's most recent data
// lies (PartitionFinder): a run of dry runs, longer than one dry run.
const PartitionSearchTimeout = 15 * time.Second

// FindingPartitionText shows while a view preview looks for its most
// recent partition.
const FindingPartitionText = "Finding the most recent partition…"

// PartitionFinder finds the filter that keeps a view's most recent data
// on its partition column. It works through the view, so it needs no
// access to the tables an authorized view reads.
type PartitionFinder interface {
	// LatestPartition returns the filter for view's preview, billed to
	// base's project under its location, byte limit and labels.
	LatestPartition(ctx context.Context, view bq.TableRef, base bq.QueryRequest) (PartitionFilter, error)
	// Prefetch starts loading view's metadata, which finds its partition
	// column in the background, without waiting.
	Prefetch(view bq.TableRef)
	// ViewLayout returns the catalog's metadata for view once its
	// partitioning is known, within PartitionSearchTimeout; false when
	// there is no answer in time.
	ViewLayout(ctx context.Context, view bq.TableRef) (*catalog.TableMeta, bool)
}

// errNoCatalog means there is no catalog store to search with.
var errNoCatalog = errors.New("app: no catalog store")

// CatalogPartitions finds partitions through the catalog store it
// returns (nil: none yet). The store searches once per view at a time
// and keeps the answer for hours, also on disk.
type CatalogPartitions func() *catalog.Store

// LatestPartition asks the store, within PartitionSearchTimeout.
func (c CatalogPartitions) LatestPartition(ctx context.Context, view bq.TableRef, base bq.QueryRequest,
) (PartitionFilter, error) {
	st := c()
	if st == nil {
		return PartitionFilter{}, errNoCatalog
	}

	res, err := st.LatestPartition(ctx, catalogRef(view), catalog.LatestPartitionOptions{
		BillingProject: base.Project,
		Location:       base.Location,
		MaxBytesBilled: base.MaxBytesBilled,
		Labels:         PreviewLabels(base.Labels, view),
		MaxWait:        PartitionSearchTimeout,
	})
	if err != nil {
		return PartitionFilter{}, err
	}

	return searchFilter(view, res)
}

// Prefetch asks the store for view's metadata (it does not wait).
func (c CatalogPartitions) Prefetch(view bq.TableRef) {
	if st := c(); st != nil {
		st.GetTable(catalogRef(view))
	}
}

// ViewLayout waits for the store to finish view's partition search.
// That costs dry runs, which are free, and loads the store makes anyway.
func (c CatalogPartitions) ViewLayout(ctx context.Context, view bq.TableRef) (*catalog.TableMeta, bool) {
	st := c()
	if st == nil {
		return nil, false
	}

	meta, ok := st.WaitForViewPartition(ctx, catalogRef(view), PartitionSearchTimeout)

	return meta, ok && meta != nil
}

func catalogRef(r bq.TableRef) catalog.TableRef {
	return catalog.TableRef{Project: r.Project, Dataset: r.Dataset, Table: r.Table}
}

// searchFilter turns the store's answer for view into a filter: since
// the most recent data, or before now when no recent window had any.
func searchFilter(view bq.TableRef, res *catalog.LatestPartitionResult) (PartitionFilter, error) {
	switch {
	case res == nil || !res.HasPartition || res.Column == "":
		return PartitionFilter{}, fmt.Errorf("%w: found no partition column on %s", ErrPreviewFilter, view)
	case res.HasData && res.Since != "":
		return PartitionFilter{Column: res.Column, Since: res.Since}, nil
	}

	// No recent window had data: the store's last resort, such as
	// `dt` < CURRENT_DATE().
	if _, before, ok := strings.Cut(res.FilterSQL, " < "); ok && before != "" {
		return PartitionFilter{Column: res.Column, Op: "<", Since: before}, nil
	}

	return PartitionFilter{}, fmt.Errorf("%w: %s has no partition with rows", ErrPreviewFilter, view)
}
