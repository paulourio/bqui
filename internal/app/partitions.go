package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/sqlorder"
)

// The inspector's Partitions tab lists a table's partitions, newest
// first. A partitioned table (or materialized view) lists its own; a view
// lists those of a base table it reads, which a dry run names. A base
// table the caller can read is listed from its dataset's
// INFORMATION_SCHEMA.PARTITIONS; one it cannot (behind an authorized
// view) from a copy of INFORMATION_SCHEMA.PARTITIONS across projects,
// which bqlang's external_information_schema_partitions_id names
// ([ui.catalog] information_schema_partitions_table).

// Bounds of a partitions listing.
const (
	// MaxPartitionRows is the most partitions a listing shows: BigQuery's
	// own limit of partitions in a table.
	MaxPartitionRows = 10_000
	// maxViewBaseTables is the most base tables of a view the plan looks
	// up; each costs a tables.get.
	maxViewBaseTables = 64
	// maxPartitionTargets is the most tables the tab's picker offers.
	maxPartitionTargets = 16
	// partitionLookups is how many tables.get a view's plan runs at once.
	partitionLookups = 4
	// PartitionPlanTimeout bounds finding a view's base tables: a few dry
	// runs and up to maxViewBaseTables lookups.
	PartitionPlanTimeout = 20 * time.Second
	// PartitionsQueryTimeout bounds a partitions listing until its rows
	// show (a metadata query that may wait for slots like any other), and
	// each lookup of the copy it reads.
	PartitionsQueryTimeout = 30 * time.Second
)

// ErrNotPartitioned means the object has no partitions to list: a table
// without partitioning, or a view that reads no partitioned table.
var ErrNotPartitioned = errors.New("app: not partitioned")

// ErrNoPartitionsSource means a base table's partitions cannot be read:
// its INFORMATION_SCHEMA is out of reach and no copy is configured.
var ErrNoPartitionsSource = errors.New("app: no readable source of partitions")

// ErrPartitionsTimeout means a partitions query did not finish within
// PartitionsQueryTimeout; its job was cancelled.
var ErrPartitionsTimeout = errors.New("app: partitions query did not finish in time")

// PartitionUnit is how a table's partition IDs read: a time unit, an
// integer range, or unknown (a base table the caller cannot read, whose
// IDs are read by their shape).
type PartitionUnit string

// Partition units.
const (
	UnitUnknown PartitionUnit = ""
	UnitHour    PartitionUnit = "HOUR"
	UnitDay     PartitionUnit = "DAY"
	UnitMonth   PartitionUnit = "MONTH"
	UnitYear    PartitionUnit = "YEAR"
	UnitRange   PartitionUnit = "RANGE"
)

// PartitionTarget is a table whose partitions the tab can list.
type PartitionTarget struct {
	Table      bq.TableRef
	Unit       PartitionUnit // UnitUnknown when the table cannot be read
	Column     string        // its partition column ("" when unknown)
	ColumnType string        // Column's type: DATE, TIMESTAMP, DATETIME or INT64 ("" when unknown)
	Interval   int64         // an integer range's width (0 when unknown or not a range)
	RangeEnd   int64         // an integer range's end, exclusive (with Interval)
	Readable   bool          // tables.get succeeded: INFORMATION_SCHEMA is likely readable too
	Exposed    bool          // the view has Column as a column of its own
}

// PartitionSnapshot is the copy of INFORMATION_SCHEMA.PARTITIONS that
// answers for tables the caller cannot read: bqlang's
// external_information_schema_partitions_id. The copy holds each
// partition's current row, so it is read whole.
type PartitionSnapshot struct {
	ID string // project.dataset.table ("": none)
}

// partitionTarget describes t, or ok is false when it is not
// partitioned.
func partitionTarget(ref bq.TableRef, t *bigquery.Table) (PartitionTarget, bool) {
	out := PartitionTarget{Table: ref, Readable: true}

	switch {
	case t == nil:
		return out, false
	case t.RangePartitioning != nil:
		out.Unit, out.Column, out.ColumnType = UnitRange, t.RangePartitioning.Field, "INT64"
		if r := t.RangePartitioning.Range; r != nil {
			out.Interval, out.RangeEnd = r.Interval, r.End
		}
	case t.TimePartitioning != nil:
		out.Unit, out.Column = PartitionUnit(strings.ToUpper(t.TimePartitioning.Type)), t.TimePartitioning.Field
		if out.Unit == UnitUnknown {
			out.Unit = UnitDay // BigQuery's default type
		}

		if out.Column == "" {
			out.Column, out.ColumnType = ingestionTime, "TIMESTAMP"
		} else if f := fieldNamed(t, out.Column); f != nil {
			out.ColumnType = sqlTypeName(f.Type)
		}
	default:
		return out, false
	}

	return out, true
}

// ingestionTime is the pseudo-column of an ingestion-time partitioned
// table.
const ingestionTime = "_PARTITIONTIME"

// sqlTypeName is a REST schema type in GoogleSQL's name: INTEGER is
// INT64.
func sqlTypeName(typ string) string {
	switch typ = strings.ToUpper(typ); typ {
	case "INTEGER":
		return "INT64"
	default:
		return typ
	}
}

// isViewType reports whether a table type stores no rows of its own.
func isViewType(typ string) bool { return typ == "VIEW" }

// CanListPartitions reports whether the Partitions tab applies to t: a
// partitioned table or materialized view, or a view, whose base tables
// are found when the tab shows.
func CanListPartitions(t *bigquery.Table) bool {
	if t == nil {
		return false
	}

	if isViewType(t.Type) {
		return true
	}

	_, ok := partitionTarget(bq.TableRef{}, t)

	return ok
}

// referencedTabler dry-runs a query as a job (bq.Client.ReferencedTables).
type referencedTabler interface {
	ReferencedTables(ctx context.Context, req bq.QueryRequest) ([]bq.TableRef, error)
}

// PartitionTargets returns the tables whose partitions the Partitions tab
// of ref can list, the default one first. meta is ref's metadata (nil:
// looked up). A table or materialized view lists itself. A view lists
// the partitioned base tables a dry run names, those whose partition
// column the view has first; a base table the caller cannot read is kept
// with an unknown unit. It looks up at most maxViewBaseTables and offers
// at most maxPartitionTargets, logging what each cut leaves out. It
// fails with ErrNotPartitioned when there is none. base gives
// the dry runs' billing project and location; the whole search is
// bounded by PartitionPlanTimeout.
func (rn *Runner) PartitionTargets(ctx context.Context, ref bq.TableRef, meta *bigquery.Table, base bq.QueryRequest,
) ([]PartitionTarget, error) {
	ctx, cancel := context.WithTimeout(ctx, PartitionPlanTimeout)
	defer cancel()

	tables := rn.opts.Metadata
	if tables == nil {
		return nil, errors.New("app: table metadata is unavailable")
	}

	if meta == nil {
		var err error
		if meta, err = tables.GetTable(ctx, ref); err != nil {
			return nil, err
		}
	}

	if !isViewType(meta.Type) {
		t, ok := partitionTarget(ref, meta)
		if !ok {
			return nil, fmt.Errorf("%w: %s has no partitioning", ErrNotPartitioned, ref)
		}

		return []PartitionTarget{t}, nil
	}

	dr, ok := rn.opts.Backend.(referencedTabler)
	if !ok {
		return nil, errors.New("app: this backend cannot name a view's base tables")
	}

	refs, dropped, err := viewBaseTables(ctx, dr, ref, meta, base)
	if err != nil {
		return nil, err
	}

	if dropped > 0 {
		rn.log.Warn("partitions: view reads more base tables than the plan looks up",
			"view", ref.String(), "looked_up", len(refs), "left_out", dropped)
	}

	targets, err := lookupTargets(ctx, tables, refs, meta)
	if err != nil {
		return nil, err
	}

	if len(targets) == 0 {
		return nil, fmt.Errorf("%w: %s reads no partitioned table", ErrNotPartitioned, ref)
	}

	if len(targets) > maxPartitionTargets {
		rn.log.Warn("partitions: view reads more partitioned tables than the picker offers",
			"view", ref.String(), "offered", maxPartitionTargets, "left_out", len(targets)-maxPartitionTargets)
		targets = targets[:maxPartitionTargets]
	}

	return targets, nil
}

// viewBaseTables returns the tables view reads, without view itself and
// without repeats, at most maxViewBaseTables, and how many more it left
// out. A dry run of SELECT *
// names them, unless a base table requires a partition filter: BigQuery
// then names that table instead, and the next dry run adds a filter on
// the view's column of that name that keeps every row, as long as the
// view has one (at most maxPartitionFilters of them).
func viewBaseTables(ctx context.Context, dr referencedTabler, view bq.TableRef, meta *bigquery.Table,
	base bq.QueryRequest,
) ([]bq.TableRef, int, error) {
	var (
		found   []bq.TableRef
		dropped []bq.TableRef
		filters []PartitionFilter
	)

	add := func(t bq.TableRef) {
		switch {
		case t == view || slices.Contains(found, t) || slices.Contains(dropped, t):
		case len(found) < maxViewBaseTables:
			found = append(found, t)
		case len(dropped) < maxViewBaseTables:
			// Kept only to count each left-out table once.
			dropped = append(dropped, t)
		}
	}

	for {
		refs, err := dr.ReferencedTables(ctx, bq.QueryRequest{
			Project: base.Project, Location: base.Location, SQL: previewFilteredSQL(view, 1, filters),
		})
		if err == nil {
			for _, t := range refs {
				add(t)
			}

			return found, len(dropped), nil
		}

		table, cols, ok := requiredPartitionFilter(err)
		if !ok {
			if len(found) > 0 {
				// A later dry run failed: the tables the earlier errors
				// named are still worth listing.
				return found, len(dropped), nil
			}

			return nil, 0, err
		}

		add(table)

		f, ok := keepAllFilter(meta, table, cols)
		if !ok || canAddFilter(filters, table) != nil {
			// No filter makes the next dry run pass: the tables the
			// errors named are the ones to list.
			return found, len(dropped), nil //nolint:nilerr // the error named the table; it is not a failure
		}

		filters = append(filters, f)
	}
}

// keepAllFilter is a filter on the view's column among cols that keeps
// every row, which satisfies a table's partition filter requirement in a
// dry run. ok is false when the view has no such column or its type has
// no smallest literal.
func keepAllFilter(view *bigquery.Table, table bq.TableRef, cols []string) (PartitionFilter, bool) {
	col := viewColumn(view, cols)
	if col == "" {
		return PartitionFilter{}, false
	}

	var typ string

	for _, f := range view.Schema.Fields {
		if f.Name == col {
			typ = strings.ToUpper(f.Type)
		}
	}

	lowest := map[string]string{
		"DATE":      "DATE '0001-01-01'",
		"DATETIME":  "DATETIME '0001-01-01 00:00:00'",
		"TIMESTAMP": "TIMESTAMP '0001-01-01 00:00:00+00'",
		"INTEGER":   "-9223372036854775807",
		"INT64":     "-9223372036854775807",
	}[typ]

	if lowest == "" {
		return PartitionFilter{}, false
	}

	return PartitionFilter{Table: table, Column: col, Op: ">=", Since: lowest}, true
}

// lookupTargets looks up refs, partitionLookups at a time, and keeps the
// partitioned ones and those the caller cannot read, the ones whose
// partition column view has first. A lookup that fails otherwise (a 500,
// a timeout) skips its table; it fails the whole plan only when no table
// is left to offer.
func lookupTargets(ctx context.Context, tables tableGetter, refs []bq.TableRef, view *bigquery.Table,
) ([]PartitionTarget, error) {
	metas := make([]*bigquery.Table, len(refs))
	errs := make([]error, len(refs))
	sem := make(chan struct{}, partitionLookups)

	var wg sync.WaitGroup

	for i, ref := range refs {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()

			metas[i], errs[i] = tables.GetTable(ctx, ref)
		})
	}

	wg.Wait()

	var (
		out    []PartitionTarget
		failed error
	)

	for i, ref := range refs {
		switch {
		case errs[i] != nil && unreadable(errs[i]):
			out = append(out, PartitionTarget{Table: ref})
		case errs[i] != nil:
			if failed == nil {
				failed = fmt.Errorf("app: looking up %s: %w", ref, errs[i])
			}
		case isViewType(metas[i].Type):
			// BigQuery names base tables; a view here has nothing to list.
		default:
			if t, ok := partitionTarget(ref, metas[i]); ok {
				t.Exposed = viewColumn(view, []string{t.Column}) != ""
				out = append(out, t)
			}
		}
	}

	if len(out) == 0 && failed != nil {
		return nil, failed
	}

	slices.SortStableFunc(out, func(a, b PartitionTarget) int {
		switch {
		case a.Exposed == b.Exposed:
			return 0
		case a.Exposed:
			return -1
		default:
			return 1
		}
	})

	return out, nil
}

// unreadable reports whether err is BigQuery refusing a table to the
// caller (403) or hiding it (404).
func unreadable(err error) bool {
	denied := func(code int) bool { return code == http.StatusForbidden || code == http.StatusNotFound }

	if g, ok := errors.AsType[*googleapi.Error](err); ok {
		return denied(g.Code)
	}

	qe, ok := errors.AsType[*bq.QueryError](err)

	return ok && denied(qe.Status)
}

// Partitions lists t's partitions, newest first, at most
// MaxPartitionRows: from INFORMATION_SCHEMA.PARTITIONS when t is
// readable, else from snap (also when t's INFORMATION_SCHEMA turns out
// to be denied). base gives the billing project, location,
// byte limit and labels; the query is cancelled after
// PartitionsQueryTimeout.
func (rn *Runner) Partitions(t PartitionTarget, base bq.QueryRequest, snap PartitionSnapshot) *Run {
	r, ctx := rn.newRun(RunKindPreview, PartitionsTitle(t.Table, ""))
	// A preview's bounds, but for its rows: a table's partitions, which
	// load a fetch window at a time like a query's.
	r.maxRows = MaxPartitionRows
	r.pager.want.Store(min(rn.opts.FetchWindow, r.maxRows))
	r.restRows = true

	go func() {
		defer close(r.done)

		err := rn.listPartitions(ctx, r, t, base, snap)
		if err != nil && t.Readable && snap.ID != "" && unreadable(err) && ctx.Err() == nil {
			// tables.get passed but the dataset's INFORMATION_SCHEMA is
			// denied: the copy may still answer.
			t.Readable = false
			err = rn.listPartitions(ctx, r, t, base, snap)
		}

		if errors.Is(err, ErrPartitionsTimeout) {
			// The timeout cancelled ctx: finish as failed, not cancelled.
			r.finish(context.Background(), err)

			return
		}

		r.finish(ctx, err)
	}()

	rn.notify(r)

	return r
}

// listPartitions runs t's partitions query as r's, naming in r's title
// the copy it reads, if any.
func (rn *Runner) listPartitions(ctx context.Context, r *Run, t PartitionTarget, base bq.QueryRequest,
	snap PartitionSnapshot,
) error {
	lookup, cancel := context.WithTimeout(ctx, rn.partitionsTimeout)
	req, source, err := rn.partitionsRequest(lookup, t, base, snap)
	timedOut := errors.Is(lookup.Err(), context.DeadlineExceeded) && ctx.Err() == nil

	cancel()

	switch {
	case err != nil && timedOut:
		return fmt.Errorf("%w (%s)", ErrPartitionsTimeout, rn.partitionsTimeout)
	case err != nil:
		return err
	}

	if source != "" {
		r.update(func(s *RunSnapshot) { s.Title = PartitionsTitle(t.Table, source) })
	}

	// The timeout bounds the listing until its rows show: a read that
	// stalls ends the run instead of leaving the tab running.
	return rn.queryWithin(ctx, r, req, rn.partitionsTimeout, ErrPartitionsTimeout, true)
}

// PartitionsTitle is the title of a partitions run: the table, and the
// copy it was read from ("": its INFORMATION_SCHEMA).
func PartitionsTitle(table bq.TableRef, snapshot string) string {
	if snapshot == "" {
		return "Partitions of " + table.String()
	}

	return "Partitions of " + table.String() + ", from " + snapshot
}

// partitionsRequest is the query that lists t's partitions, and the copy
// of INFORMATION_SCHEMA.PARTITIONS it reads ("": t's own).
func (rn *Runner) partitionsRequest(ctx context.Context, t PartitionTarget, base bq.QueryRequest, snap PartitionSnapshot,
) (bq.QueryRequest, string, error) {
	req := base
	req.DryRun, req.DefaultDataset = false, nil
	req.Labels = objectLabels(base.Labels, t.Table, "partitions")

	if t.Readable {
		req.SQL = partitionsSQL(t)

		return req, "", nil
	}

	if snap.ID == "" {
		return req, "", fmt.Errorf("%w: %s cannot be read, so its INFORMATION_SCHEMA.PARTITIONS is out of reach. "+
			"Set [ui.catalog] information_schema_partitions_table to a copy of INFORMATION_SCHEMA.PARTITIONS",
			ErrNoPartitionsSource, t.Table)
	}

	ref, cols, location, err := rn.partitionsCopy(ctx, base, snap)
	if err != nil {
		return req, "", err
	}

	req.SQL = snapshotPartitionsSQL(ref, cols, t)

	if location != "" {
		req.Location = location // the copy may live in another region than the view
	}

	return req, ref.String(), nil
}

// partitionsCopy reads the copy of INFORMATION_SCHEMA.PARTITIONS at snap:
// its table, its columns and its location.
func (rn *Runner) partitionsCopy(ctx context.Context, base bq.QueryRequest, snap PartitionSnapshot,
) (bq.TableRef, snapshotColumns, string, error) {
	ref, err := bq.ParseTableRef(snap.ID, base.Project)
	if err != nil {
		return ref, snapshotColumns{}, "", fmt.Errorf("app: [ui.catalog] information_schema_partitions_table: %w", err)
	}

	if rn.opts.Metadata == nil {
		return ref, snapshotColumns{}, "", errors.New("app: table metadata is unavailable")
	}

	meta, err := rn.opts.Metadata.GetTable(ctx, ref)
	if err != nil {
		return ref, snapshotColumns{}, "", fmt.Errorf("app: reading the copy of INFORMATION_SCHEMA.PARTITIONS %s: %w", ref, err)
	}

	cols, err := snapshotColumnsOf(meta)
	if err != nil {
		return ref, cols, "", fmt.Errorf("app: the copy of INFORMATION_SCHEMA.PARTITIONS %s: %w", ref, err)
	}

	return ref, cols, meta.Location, nil
}

// CopyPartitionColumn reads t's partition column, and its type, from the
// copy of INFORMATION_SCHEMA.PARTITIONS at snap, which names them on
// every row of t: one row is read. The column is zero when the copy has
// no partition_column or no row of t names one. The lookup and the query
// are cancelled after PartitionsQueryTimeout.
func (rn *Runner) CopyPartitionColumn(ctx context.Context, t PartitionTarget, base bq.QueryRequest, snap PartitionSnapshot,
) (PartitionColumn, error) {
	ctx, cancel := context.WithTimeout(ctx, rn.partitionsTimeout)
	defer cancel()

	ref, cols, location, err := rn.partitionsCopy(ctx, base, snap)
	if err != nil || cols.partitionColumn == "" {
		return PartitionColumn{}, err
	}

	req := base
	req.DryRun, req.DefaultDataset, req.SkipJobRows = false, nil, false
	req.Labels = objectLabels(base.Labels, t.Table, "partitions")
	req.SQL = copyPartitionColumnSQL(ref, cols, t.Table)

	if location != "" {
		req.Location = location
	}

	res, err := rn.opts.Backend.Query(ctx, req)
	if err != nil {
		return PartitionColumn{}, err
	}

	var page []*bigquery.TableRow
	if len(res.RawRows) > 0 {
		if jerr := json.Unmarshal(res.RawRows, &page); jerr != nil {
			return PartitionColumn{}, fmt.Errorf("app: reading the partition column of %s: %w", t.Table, jerr)
		}
	}

	if res.Schema == nil || len(page) == 0 {
		return PartitionColumn{}, nil
	}

	rows, err := bq.DecodeRows(res.Schema.Fields, page[:1])
	if err != nil {
		return PartitionColumn{}, fmt.Errorf("app: reading the partition column of %s: %w", t.Table, err)
	}

	var col PartitionColumn

	col.Name, _ = rows[0][0].(string)
	if len(rows[0]) > 1 {
		typ, _ := rows[0][1].(string)
		col.Type = sqlTypeName(strings.TrimSpace(typ))
	}

	col.Name = strings.TrimSpace(col.Name)

	return col, nil
}

// copyPartitionColumnSQL reads the partition column (and its type, when
// the copy has it) of table from the copy at ref: one row.
func copyPartitionColumnSQL(ref bq.TableRef, c snapshotColumns, table bq.TableRef) string {
	cols := sqlorder.QuoteIdent(c.partitionColumn)
	if c.partitionType != "" {
		cols += ", " + sqlorder.QuoteIdent(c.partitionType)
	}

	return "SELECT " + cols +
		"\nFROM " + ref.SQL() +
		"\nWHERE " + copyTableFilter(c, table) + " AND " + sqlorder.QuoteIdent(c.partitionColumn) + " IS NOT NULL" +
		"\nLIMIT 1"
}

// Columns of a partitions listing, in BigQuery's names but for the
// formatted ID.
var partitionStatColumns = []string{
	"total_rows", "total_logical_bytes", "total_billable_bytes", "last_modified_time", "storage_tier",
}

// partitionsSQL lists t's partitions from its dataset's
// INFORMATION_SCHEMA.PARTITIONS.
func partitionsSQL(t PartitionTarget) string {
	from := partitionsView(t.Table)

	return "SELECT " + partitionLabelSQL("partition_id", t.Unit) + " AS `partition`, " +
		strings.Join(partitionStatColumns, ", ") +
		"\nFROM " + from +
		"\nWHERE table_name = " + sqlString(t.Table.Table) + " AND total_rows > 0" +
		"\nORDER BY " + partitionOrderSQL("partition_id") +
		fmt.Sprintf("\nLIMIT %d", MaxPartitionRows)
}

// snapshotColumns are the names a copy of INFORMATION_SCHEMA.PARTITIONS
// uses, found in its schema.
type snapshotColumns struct {
	project, dataset, table, id string
	stats                       []copyColumn // the counts and sizes it has
	rows                        string       // its row count column ("": none)
	partitionColumn             string       // its partition_column column ("": none)
	partitionType               string       // its partition_type column ("": none)

	// modTime is the column holding when a partition last changed, with
	// its type: last_modified_time when the copy has one of a time type,
	// else its time-partitioning column; "" for neither. partField is the
	// copy's own time-partitioning column with its type ("": none, as for
	// ingestion-time or range partitioning). Catalog times read both; the
	// Partitions tab needs neither.
	modTime, modTimeType     string
	partField, partFieldType string
}

// copyColumn is a column of the copy, as named there, and the name the
// listing gives it: the lowercase one the tab's formats and Query
// Partitions look for, whatever case the copy uses.
type copyColumn struct{ name, as string }

// sql selects the column under its listing name.
func (c copyColumn) sql() string {
	if c.name == c.as {
		return sqlorder.QuoteIdent(c.name)
	}

	return sqlorder.QuoteIdent(c.name) + " AS " + sqlorder.QuoteIdent(c.as)
}

// snapshotStatColumns are the counts and sizes a copy may hold, in
// INFORMATION_SCHEMA's names or a shorter naming (records, bytes).
var snapshotStatColumns = append([]string{"records", "bytes"}, partitionStatColumns...)

// The listing's row counts and sizes, from INFORMATION_SCHEMA or a copy:
// the Partitions tab formats them by default.
var (
	PartitionRowColumns  = []string{"total_rows", "records"}
	PartitionByteColumns = []string{"total_logical_bytes", "total_billable_bytes", "bytes"}
)

// snapshotColumnsOf finds the columns of a copy of
// INFORMATION_SCHEMA.PARTITIONS, in either naming (project_id or
// table_catalog, …), and the columns that describe the partitioning
// (partition_column, partition_type) when it has them. These hold one
// value per table, so the listing leaves them out: CopyPartitionColumn
// reads them once.
func snapshotColumnsOf(meta *bigquery.Table) (snapshotColumns, error) {
	find := func(names ...string) *bigquery.TableFieldSchema { return fieldNamed(meta, names...) }

	var (
		out     snapshotColumns
		missing []string
	)

	for _, c := range []struct {
		dst   *string
		names []string
	}{
		{&out.project, []string{"project_id", "table_catalog"}},
		{&out.dataset, []string{"dataset_id", "table_schema"}},
		{&out.table, []string{"table_id", "table_name"}},
		{&out.id, []string{"partition_id"}},
	} {
		if f := find(c.names...); f != nil {
			*c.dst = f.Name
		} else {
			missing = append(missing, strings.Join(c.names, " or "))
		}
	}

	if len(missing) > 0 {
		return out, fmt.Errorf("it has no column %s", strings.Join(missing, ", no column "))
	}

	for _, s := range snapshotStatColumns {
		if f := find(s); f != nil {
			out.stats = append(out.stats, copyColumn{name: f.Name, as: s})

			if out.rows == "" && slices.Contains(PartitionRowColumns, s) {
				out.rows = f.Name
			}
		}
	}

	if f := find("partition_column"); f != nil {
		out.partitionColumn = f.Name
	}

	if f := find("partition_type"); f != nil {
		out.partitionType = f.Name
	}

	out.partField, out.partFieldType = timePartitionField(meta)
	out.modTime, out.modTimeType = out.partField, out.partFieldType

	if f := find("last_modified_time"); f != nil && f.Mode != "REPEATED" && isTimeType(f.Type) {
		out.modTime, out.modTimeType = f.Name, timeTypeName(f.Type)
	}

	return out, nil
}

// timePartitionField is meta's time-partitioning column and its type, when
// it is a TIMESTAMP, DATETIME or DATE column ("" otherwise).
func timePartitionField(meta *bigquery.Table) (name, typ string) {
	if meta == nil || meta.TimePartitioning == nil || meta.TimePartitioning.Field == "" {
		return "", ""
	}

	f := fieldNamed(meta, meta.TimePartitioning.Field)
	if f == nil || f.Mode == "REPEATED" || !isTimeType(f.Type) {
		return "", ""
	}

	return f.Name, timeTypeName(f.Type)
}

// isTimeType reports whether a schema type is one a copy's time column
// may have.
func isTimeType(t string) bool {
	switch timeTypeName(t) {
	case "TIMESTAMP", "DATETIME", "DATE":
		return true
	}

	return false
}

// timeTypeName is a schema type in the standard SQL name bqlang takes.
func timeTypeName(t string) string { return strings.ToUpper(t) }

// errNoCopyTimeColumn says a copy of INFORMATION_SCHEMA.PARTITIONS has
// no column catalog times can read.
var errNoCopyTimeColumn = errors.New("it has no last_modified_time column and no TIMESTAMP, DATETIME or DATE time-partitioning column")

// PartitionsCopyOf is the catalog's request to read table modification
// times from the copy of INFORMATION_SCHEMA.PARTITIONS at ref, whose
// tables.get is meta, under maxBytes (0: bqlang's own cap). It detects
// the columns as the Partitions tab does (snapshotColumnsOf).
func PartitionsCopyOf(ref bq.TableRef, meta *bigquery.Table, maxBytes int64) (catalog.PartitionsCopy, error) {
	cols, err := snapshotColumnsOf(meta)
	if err != nil {
		return catalog.PartitionsCopy{}, err
	}

	if cols.modTime == "" {
		return catalog.PartitionsCopy{}, errNoCopyTimeColumn
	}

	return catalog.PartitionsCopy{
		Table:           catalog.TableRef{Project: ref.Project, Dataset: ref.Dataset, Table: ref.Table},
		Location:        meta.Location,
		ProjectColumn:   cols.project,
		DatasetColumn:   cols.dataset,
		TableColumn:     cols.table,
		TimeColumn:      cols.modTime,
		TimeType:        cols.modTimeType,
		PartitionColumn: cols.partField,
		PartitionType:   cols.partFieldType,
		MaxBytesBilled:  maxBytes,
	}, nil
}

// fieldNamed is meta's first top-level field with one of names, case
// ignored (nil for none).
func fieldNamed(meta *bigquery.Table, names ...string) *bigquery.TableFieldSchema {
	if meta == nil || meta.Schema == nil {
		return nil
	}

	for _, n := range names {
		for _, f := range meta.Schema.Fields {
			if strings.EqualFold(f.Name, n) {
				return f
			}
		}
	}

	return nil
}

// copyTableFilter keeps the copy's rows of table.
func copyTableFilter(c snapshotColumns, table bq.TableRef) string {
	return sqlorder.QuoteIdent(c.project) + " = " + sqlString(table.Project) +
		" AND " + sqlorder.QuoteIdent(c.dataset) + " = " + sqlString(table.Dataset) +
		" AND " + sqlorder.QuoteIdent(c.table) + " = " + sqlString(table.Table)
}

// snapshotPartitionsSQL lists t's partitions from the copy at ref, which
// holds one current row per partition, so it is read whole, but for
// partitions without rows. Partition IDs read by their length:
// partition_type names the column's type, not the unit, but an INT64 one
// stays as it is.
func snapshotPartitionsSQL(ref bq.TableRef, c snapshotColumns, t PartitionTarget) string {
	id := sqlorder.QuoteIdent(c.id)

	label := partitionLabelSQL(id, t.Unit)
	if c.partitionType != "" && t.Unit == UnitUnknown {
		label = "IF(" + sqlorder.QuoteIdent(c.partitionType) + " = 'INT64', " + id + ", " + label + ")"
	}

	cols := []string{label + " AS `partition`"}
	for _, s := range c.stats {
		cols = append(cols, s.sql())
	}

	where := copyTableFilter(c, t.Table)
	if c.rows != "" {
		where += " AND " + sqlorder.QuoteIdent(c.rows) + " > 0"
	}

	return "SELECT " + strings.Join(cols, ", ") +
		"\nFROM " + ref.SQL() +
		"\nWHERE " + where +
		"\nORDER BY " + partitionOrderSQL(id) +
		fmt.Sprintf("\nLIMIT %d", MaxPartitionRows)
}

// partitionLabelSQL writes partition ID id (a SQL expression) as an ISO
// date for its unit: 20261210 as 2026-12-10, 2026121013 as
// 2026-12-10 13:00, 202612 as 2026-12. Years, integer ranges and the
// special IDs (__NULL__, __UNPARTITIONED__) stay as they are, as does an
// ID that does not parse. An unknown unit is read by the ID's length.
func partitionLabelSQL(id string, unit PartitionUnit) string {
	hour := "COALESCE(FORMAT_DATETIME('%F %H:00', SAFE.PARSE_DATETIME('%Y%m%d%H', " + id + ")), " + id + ")"
	day := "COALESCE(FORMAT_DATE('%F', SAFE.PARSE_DATE('%Y%m%d', " + id + ")), " + id + ")"
	month := "COALESCE(FORMAT_DATE('%Y-%m', SAFE.PARSE_DATE('%Y%m', " + id + ")), " + id + ")"

	switch unit {
	case UnitHour:
		return hour
	case UnitDay:
		return day
	case UnitMonth:
		return month
	case UnitYear, UnitRange:
		return id
	default:
		return "CASE LENGTH(" + id + ") WHEN 10 THEN " + hour + " WHEN 8 THEN " + day + " WHEN 6 THEN " + month +
			" ELSE " + id + " END"
	}
}

// partitionOrderSQL orders partitions newest (or highest) first. Time IDs
// of one table share a length and range IDs are integers, so both order
// as integers. __UNPARTITIONED__, which is not, comes first and __NULL__
// last. At MaxPartitionRows, a table's 10,000 partitions plus both, the
// listing's cut drops __NULL__.
func partitionOrderSQL(id string) string {
	return id + " = '__NULL__', SAFE_CAST(" + id + " AS INT64) DESC NULLS FIRST, " + id + " DESC"
}

// partitionsView is the INFORMATION_SCHEMA.PARTITIONS view of t's dataset.
func partitionsView(t bq.TableRef) string {
	return sqlorder.QuoteIdent(t.Project + "." + t.Dataset + ".INFORMATION_SCHEMA.PARTITIONS")
}
