package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// A view that reads a table with require_partition_filter cannot be
// previewed with a bare LIMIT query: BigQuery rejects it ("Cannot query
// over table … without a filter over column(s) …"). Its preview instead
// keeps the latest partition of each such table, with a filter on the
// view's column of the same name: col >= the partition's start.

// maxPartitionFilters bounds the tables a preview filters: each one
// costs a dry run, a table lookup and a partitions query.
const maxPartitionFilters = 4

// PartitionFilter is a filter a view preview adds for a table that
// requires one.
type PartitionFilter struct {
	Table  bq.TableRef // the table that requires a partition filter
	Column string      // the view's column the filter is on
	Op     string      // the comparison: ">=" (when empty) or "<"
	Since  string      // what Column compares to: a SQL literal or CURRENT_DATE()
}

// SQL is the filter's condition.
func (f PartitionFilter) SQL() string {
	return "`" + f.Column + "` " + f.op() + " " + f.Since
}

// Text is the condition as shown, such as "dt >= '2026-12-03'".
func (f PartitionFilter) Text() string {
	return f.Column + " " + f.op() + " " + f.Since
}

func (f PartitionFilter) op() string {
	if f.Op == "" {
		return ">="
	}

	return f.Op
}

// previewFilteredSQL is previewSQL with filters' conditions.
func previewFilteredSQL(ref bq.TableRef, rows int64, filters []PartitionFilter) string {
	if len(filters) == 0 {
		return previewSQL(ref, rows)
	}

	conds := make([]string, len(filters))
	for i, f := range filters {
		conds[i] = f.SQL()
	}

	//nolint:unqueryvet // previews show every column, like the console
	return fmt.Sprintf("SELECT * FROM %s WHERE %s LIMIT %d", ref.SQL(), strings.Join(conds, " AND "), rows)
}

// partitionFilterRE matches BigQuery's error for a query that reads a
// table requiring a partition filter without one.
var partitionFilterRE = regexp.MustCompile(
	`(?i)cannot query over table '([^']+)' without a filter over column\(s\) (.+?) that can be used for partition elimination`)

var quotedRE = regexp.MustCompile(`'([^']+)'`)

// requiredPartitionFilter returns the table and columns err names when
// it is BigQuery's error for a missing partition filter.
func requiredPartitionFilter(err error) (bq.TableRef, []string, bool) {
	if err == nil {
		return bq.TableRef{}, nil, false
	}

	m := partitionFilterRE.FindStringSubmatch(err.Error())
	if m == nil {
		return bq.TableRef{}, nil, false
	}

	ref, perr := bq.ParseTableRef(m[1], "")
	if perr != nil {
		return bq.TableRef{}, nil, false
	}

	var cols []string
	for _, c := range quotedRE.FindAllStringSubmatch(m[2], -1) {
		cols = append(cols, c[1])
	}

	return ref, cols, len(cols) > 0
}

// tableGetter looks up table metadata (Backend's GetTable).
type tableGetter interface {
	GetTable(ctx context.Context, ref bq.TableRef) (*bigquery.Table, error)
}

// ErrPreviewFilter means a view's preview could not find a partition
// filter for a table it reads that requires one.
var ErrPreviewFilter = errors.New("app: no partition filter for the preview")

// errPartitionSearchSlow means finding the most recent partition took
// longer than its bound (PartitionSearchTimeout).
var errPartitionSearchSlow = errors.New("app: finding the most recent partition took too long")

// planFilters dry-runs view's preview (rows rows) under base (project,
// location, labels, byte limit), adding a filter for each table the
// dry run says requires one, at most maxPartitionFilters. The first
// filter comes from the finder, which works through the view (the
// tables of an authorized view are out of the caller's reach); the
// others, and the first when the finder fails, from the table's
// INFORMATION_SCHEMA.PARTITIONS. progress (nil: none) hears
// FindingPartitionText before the finder runs. Each dry run and each
// partitions lookup is bounded by e.timeout, the finder by
// e.searchTimeout. It returns the last dry run's bytes and the filters.
func (e *PreviewEstimates) planFilters(ctx context.Context, view bq.TableRef, base bq.QueryRequest, rows int64,
	progress func(string),
) (int64, []PartitionFilter, error) {
	var filters []PartitionFilter

	for {
		res, err := e.dryRun(ctx, bq.QueryRequest{
			SQL: previewFilteredSQL(view, rows, filters), Project: base.Project, Location: base.Location, DryRun: true,
		})
		if err == nil {
			return res.BytesProc, filters, nil
		}

		table, cols, ok := requiredPartitionFilter(err)
		if !ok {
			return 0, nil, err
		}

		if cerr := canAddFilter(filters, table); cerr != nil {
			return 0, nil, cerr
		}

		var f PartitionFilter

		if len(filters) == 0 && e.finder != nil {
			if progress != nil {
				progress(FindingPartitionText)
			}

			f, err = e.search(ctx, view, base, table, cols)
		} else {
			f, err = e.lookup(ctx, view, base, table, cols)
		}

		if err != nil {
			return 0, nil, err
		}

		f.Table = table
		filters = append(filters, f)
	}
}

// dryRun runs req within e.timeout.
func (e *PreviewEstimates) dryRun(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	sub, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()

	res, err := e.be.Query(sub, req)
	if err != nil && ctx.Err() == nil && errors.Is(sub.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("app: the dry run took longer than %s: %w", e.timeout, context.DeadlineExceeded)
	}

	return res, err
}

// search asks the finder for view's filter within e.searchTimeout. When
// it fails, the partitions of table decide (when readable); their error
// stands only when there was no catalog to search.
func (e *PreviewEstimates) search(ctx context.Context, view bq.TableRef, base bq.QueryRequest, table bq.TableRef,
	cols []string,
) (PartitionFilter, error) {
	sub, cancel := context.WithTimeout(ctx, e.searchTimeout)
	defer cancel()

	f, err := e.finder.LatestPartition(sub, view, base)
	if err == nil || ctx.Err() != nil {
		return f, err
	}

	if errors.Is(sub.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("%w (%s): %w", errPartitionSearchSlow, e.searchTimeout, context.DeadlineExceeded)
	}

	f, lerr := e.lookup(ctx, view, base, table, cols)
	if lerr == nil {
		return f, nil
	}

	if errors.Is(err, errNoCatalog) {
		return PartitionFilter{}, lerr
	}

	return PartitionFilter{}, err
}

// lookup builds table's filter from its partitions within e.timeout,
// which needs access to table.
func (e *PreviewEstimates) lookup(ctx context.Context, view bq.TableRef, base bq.QueryRequest, table bq.TableRef,
	cols []string,
) (PartitionFilter, error) {
	if e.tables == nil {
		return PartitionFilter{}, fmt.Errorf("%w: %s requires one and table metadata is unavailable", ErrPreviewFilter, table)
	}

	sub, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()

	f, err := partitionFilter(sub, e.be, e.tables, view, table, cols, base)
	if err != nil && ctx.Err() == nil && errors.Is(sub.Err(), context.DeadlineExceeded) {
		return PartitionFilter{}, fmt.Errorf("app: the partitions lookup of %s took longer than %s: %w",
			table, e.timeout, context.DeadlineExceeded)
	}

	return f, err
}

// canAddFilter reports why no filter for table can join filters: table
// already has one (the view does not pass it down) or the bound is
// reached.
func canAddFilter(filters []PartitionFilter, table bq.TableRef) error {
	for _, f := range filters {
		if f.Table == table {
			return fmt.Errorf("%w: %s still requires a filter after the preview filtered `%s` (the view may change the column)",
				ErrPreviewFilter, table, f.Column)
		}
	}

	if len(filters) == maxPartitionFilters {
		return fmt.Errorf("%w: the view reads more than %d tables that require a partition filter",
			ErrPreviewFilter, maxPartitionFilters)
	}

	return nil
}

// partitionFilter builds the filter for table, which requires one on
// any of cols: the first of them view has, from table's latest partition.
func partitionFilter(ctx context.Context, be QueryBackend, tables tableGetter, viewRef, table bq.TableRef,
	cols []string, base bq.QueryRequest,
) (PartitionFilter, error) {
	view, err := tables.GetTable(ctx, viewRef)
	if err != nil {
		return PartitionFilter{}, err
	}

	col := viewColumn(view, cols)
	if col == "" {
		return PartitionFilter{}, fmt.Errorf("%w: %s requires a filter on %s, which the view does not have as a column",
			ErrPreviewFilter, table, strings.Join(cols, ", "))
	}

	meta, err := tables.GetTable(ctx, table)
	if err != nil {
		return PartitionFilter{}, err
	}

	id, err := latestPartition(ctx, be, table, base)
	if err != nil {
		return PartitionFilter{}, err
	}

	since, err := partitionStart(meta, id)
	if err != nil {
		return PartitionFilter{}, fmt.Errorf("%w: %s: %w", ErrPreviewFilter, table, err)
	}

	return PartitionFilter{Table: table, Column: col, Since: since}, nil
}

// viewColumn returns the first of cols that is a top-level column of
// view, spelled as the view spells it ("" for none).
func viewColumn(view *bigquery.Table, cols []string) string {
	if view == nil || view.Schema == nil {
		return ""
	}

	for _, c := range cols {
		for _, f := range view.Schema.Fields {
			if strings.EqualFold(f.Name, c) {
				return f.Name
			}
		}
	}

	return ""
}

// latestPartition returns the ID of table's latest partition with rows
// (INFORMATION_SCHEMA.PARTITIONS, a metadata query billed to base's
// project under its byte limit and labels).
func latestPartition(ctx context.Context, be QueryBackend, table bq.TableRef, base bq.QueryRequest) (string, error) {
	req := base
	req.DryRun, req.DefaultDataset, req.MaxInlineRows = false, nil, 1
	req.Labels = PreviewLabels(base.Labels, table)
	req.SQL = latestPartitionSQL(table)

	res, err := be.Query(ctx, req)
	if err != nil {
		return "", err
	}

	id, err := firstCell(res.RawRows)
	if err != nil {
		return "", fmt.Errorf("app: reading the partitions of %s: %w", table, err)
	}

	if id == "" {
		return "", fmt.Errorf("%w: %s has no partition with rows", ErrPreviewFilter, table)
	}

	return id, nil
}

// firstCell returns the first row's first value of a raw rows page
// ("" when there is none or it is NULL).
func firstCell(raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}

	var rows []struct {
		F []struct {
			V *string `json:"v"`
		} `json:"f"`
	}

	if err := json.Unmarshal(raw, &rows); err != nil {
		return "", err
	}

	if len(rows) == 0 || len(rows[0].F) == 0 || rows[0].F[0].V == nil {
		return "", nil
	}

	return *rows[0].F[0].V, nil
}

// latestPartitionSQL lists table's latest partition with rows. Range
// partition IDs are integers, time ones digits of one length: both order
// as integers.
func latestPartitionSQL(table bq.TableRef) string {
	partitions := "`" + table.Project + "." + table.Dataset + ".INFORMATION_SCHEMA.PARTITIONS`"

	return "SELECT partition_id FROM " + partitions + " WHERE table_name = " + sqlString(table.Table) +
		" AND partition_id NOT IN ('__NULL__', '__UNPARTITIONED__') AND total_rows > 0" +
		" ORDER BY SAFE_CAST(partition_id AS INT64) DESC LIMIT 1"
}

// sqlString quotes s as a GoogleSQL string literal.
func sqlString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\r", `\r`).Replace(s) + "'"
}

// partitionStart returns where partition id of table t starts, as a SQL
// literal: an integer for range partitioning, else a string literal that
// GoogleSQL coerces to the column's DATE, DATETIME or TIMESTAMP.
func partitionStart(t *bigquery.Table, id string) (string, error) {
	if t.RangePartitioning != nil {
		if _, err := strconv.ParseInt(id, 10, 64); err != nil {
			return "", fmt.Errorf("range partition %q is not an integer", id)
		}

		return id, nil
	}

	if t.TimePartitioning == nil {
		return "", errors.New("the table is not partitioned")
	}

	for _, c := range id {
		if c < '0' || c > '9' {
			return "", fmt.Errorf("time partition %q is not a date", id)
		}
	}

	switch len(id) {
	case 4: // YEAR
		return "'" + id + "-01-01'", nil
	case 6: // MONTH
		return "'" + id[:4] + "-" + id[4:] + "-01'", nil
	case 8: // DAY
		return "'" + id[:4] + "-" + id[4:6] + "-" + id[6:] + "'", nil
	case 10: // HOUR
		return "'" + id[:4] + "-" + id[4:6] + "-" + id[6:8] + " " + id[8:] + ":00:00'", nil
	default:
		return "", fmt.Errorf("time partition %q is not a date", id)
	}
}
