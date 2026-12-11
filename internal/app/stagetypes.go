package app

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/paulourio/bqlang/catalog"
)

// ColumnTypes returns the BigQuery type of column (a dotted path) of
// table, as a plan's READ names it ("project.dataset.table"); "" when
// unknown. A nil ColumnTypes knows none.
type ColumnTypes func(table, column string) string

// MaxTypeTables bounds the tables one stage render looks up; tables past
// it have no known types.
const MaxTypeTables = 32

// StageTypesWait bounds the wait for the tables that type a stage's
// columns (WaitMissing, when ctx has no deadline sooner).
const StageTypesWait = 10 * time.Second

// CatalogColumnTypes answers ColumnTypes from the catalog store's
// memory only (Store.PeekTable: no disk, no fetch), so it is safe on the
// main thread. Tables it lacks are listed in Missing, up to
// MaxTypeTables. Not safe for concurrent use: one per render.
type CatalogColumnTypes struct {
	store   *catalog.Store
	metas   map[string]*catalog.TableMeta // nil: not in memory, or skipped
	missing []catalog.TableRef
	capped  bool // the table bound was reached (logged once)
}

// NewCatalogColumnTypes returns column types read from st; nil for a nil
// store.
func NewCatalogColumnTypes(st *catalog.Store) *CatalogColumnTypes {
	if st == nil {
		return nil
	}

	return &CatalogColumnTypes{store: st, metas: make(map[string]*catalog.TableMeta)}
}

// Lookup is the ColumnTypes c answers; nil for a nil c.
func (c *CatalogColumnTypes) Lookup() ColumnTypes {
	if c == nil {
		return nil
	}

	return c.columnType
}

func (c *CatalogColumnTypes) columnType(table, column string) string {
	col, ok := c.table(table).FindField(strings.Split(column, ".")...)
	if !ok {
		return ""
	}

	return col.SQLType()
}

// table is the metadata of table in the store's memory, nil when it is
// not there (it is then listed as missing), not a whole reference, a
// wildcard, or past MaxTypeTables.
func (c *CatalogColumnTypes) table(table string) *catalog.TableMeta {
	if m, ok := c.metas[table]; ok {
		return m
	}

	if len(c.metas) >= MaxTypeTables {
		if !c.capped {
			c.capped = true
			slog.Default().Debug("stage column types: table bound reached; later tables stay untyped", "max", MaxTypeTables, "table", table)
		}

		return nil
	}

	ref, err := catalog.ParseTableRef(table)
	if err != nil || ref.Project == "" || ref.Dataset == "" || ref.Table == "" || strings.HasSuffix(ref.Table, "*") {
		c.metas[table] = nil

		return nil
	}

	m, ok := c.store.PeekTable(ref)
	if !ok {
		m = nil
		c.missing = append(c.missing, ref)
	}

	c.metas[table] = m

	return m
}

// Missing lists the tables a lookup asked for that the store's memory
// lacks, each once.
func (c *CatalogColumnTypes) Missing() []catalog.TableRef {
	if c == nil {
		return nil
	}

	return c.missing
}

// WaitMissing loads the missing tables (disk cache, then a fetch) until
// ctx ends: it asks the store for every one first, so their fetches
// overlap, then waits for each with the time left; true when any
// arrived. Run it off the main thread.
func (c *CatalogColumnTypes) WaitMissing(ctx context.Context) bool {
	if c == nil {
		return false
	}

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(StageTypesWait)
	}

	arrived := false

	for _, ref := range c.missing {
		if _, ok := c.store.GetTable(ref); ok { // a miss enqueues its fetch
			arrived = true
		}
	}

	for _, ref := range c.missing {
		left := time.Until(deadline)
		if left <= 0 || ctx.Err() != nil {
			break
		}

		if _, ok := c.store.WaitForTable(ctx, ref, left); ok {
			arrived = true
		}
	}

	return arrived
}

// Store is the store c reads.
func (c *CatalogColumnTypes) Store() *catalog.Store {
	if c == nil {
		return nil
	}

	return c.store
}
