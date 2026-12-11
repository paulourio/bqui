package app

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// The Partitions tab's Query Partition(s) action writes a query of the
// partitions selected in the listing: = for one, BETWEEN for rows that
// follow each other in the listing, IN for others. A partition whose
// column holds more than its start (a TIMESTAMP column split by day, a
// month of dates, an integer range wider than 1) is filtered as a
// half-open range instead, one per run of rows, so the filter keeps every
// row of the partitions and prunes the others.

// MaxPartitionTerms is the most values or ranges a partition filter
// lists; a longer selection is refused.
const MaxPartitionTerms = 500

// ErrPartitionQuery is the error Query Partition(s) refuses with; its
// text reads as a status message.
var ErrPartitionQuery = errors.New("cannot query these partitions")

// PartitionColumn is the column a partition filter reads.
type PartitionColumn struct {
	Name     string
	Type     string        // DATE, TIMESTAMP, DATETIME or INT64 ("": unknown)
	Unit     PartitionUnit // UnitUnknown: read from the labels
	Interval int64         // an integer range's width (0: unknown)
	End      int64         // an integer range's end, exclusive (with Interval)
}

// PartitionPick is a partition selected in a listing: its row there
// (newest first) and its label (the listing's partition column).
type PartitionPick struct {
	Row   int64
	Label string
}

// PartitionQuerySource is the table Query Partitions reads, and its
// partition column. shown is the inspected object and meta its metadata;
// t is the listed table and listed the column a copy of
// INFORMATION_SCHEMA.PARTITIONS names for it (partition_column and
// partition_type), used when t could not be read. A view is queried
// itself when it has a column of that name, so the filter prunes through
// it; otherwise its base table is, when the caller can read it.
func PartitionQuerySource(shown bq.TableRef, meta *bigquery.Table, t PartitionTarget, listed PartitionColumn,
) (bq.TableRef, PartitionColumn, error) {
	col := PartitionColumn{Name: t.Column, Type: t.ColumnType, Unit: t.Unit, Interval: t.Interval, End: t.RangeEnd}
	if col.Name == "" {
		col.Name, col.Type = strings.TrimSpace(listed.Name), sqlTypeName(strings.TrimSpace(listed.Type))
	}

	if col.Name == "" {
		return bq.TableRef{}, col, fmt.Errorf("%w: the listing does not name the partition column of %s", ErrPartitionQuery, t.Table)
	}

	if meta == nil || !isViewType(meta.Type) {
		return shown, col, nil
	}

	if f := fieldNamed(meta, col.Name); f != nil {
		col.Name = f.Name
		if typ := sqlTypeName(f.Type); typ != "" {
			col.Type = typ
		}

		return shown, col, nil
	}

	if t.Readable {
		return t.Table, col, nil
	}

	return bq.TableRef{}, col, fmt.Errorf("%w: %s has no column %s, and you cannot read %s",
		ErrPartitionQuery, shown, col.Name, t.Table)
}

// listedPartition is a parsed partition label.
type listedPartition struct {
	row   int64
	start time.Time // a time partition's start
	num   int64     // an integer range's start
}

// PartitionWhere is the filter that keeps the picked partitions of col's
// table: = for one partition, BETWEEN for a run of rows that follow each
// other in the listing, IN for others; half-open ranges where the column
// holds more than the partition start. The __NULL__ partition adds IS
// NULL. It refuses __UNPARTITIONED__, labels it cannot read, an integer
// range of unknown width and more than MaxPartitionTerms values or
// ranges.
func PartitionWhere(col PartitionColumn, picks []PartitionPick) (string, error) {
	if len(picks) == 0 {
		return "", fmt.Errorf("%w: no partition is selected", ErrPartitionQuery)
	}

	picks = slices.SortedFunc(slices.Values(picks), func(a, b PartitionPick) int { return cmp.Compare(a.Row, b.Row) })

	unit, parts, null, err := parsePicks(col, picks)
	if err != nil {
		return "", err
	}

	name := filterIdent(col.Name)

	var where string

	if len(parts) > 0 {
		where, err = partitionTerms(col, unit, name, parts)
		if err != nil {
			return "", err
		}
	}

	switch {
	case !null:
		return where, nil
	case where == "":
		return name + " IS NULL", nil
	default:
		return where + " OR " + name + " IS NULL", nil
	}
}

// parsePicks reads the picks' labels in col's unit (or the one their
// shape gives, which all must share), leaving out __NULL__, which it
// reports.
func parsePicks(col PartitionColumn, picks []PartitionPick) (PartitionUnit, []listedPartition, bool, error) {
	unit := col.Unit
	if col.Type == "INT64" {
		unit = UnitRange
	}

	var (
		parts []listedPartition
		null  bool
	)

	for _, pk := range picks {
		label := strings.TrimSpace(pk.Label)

		switch label {
		case "__NULL__":
			null = true

			continue
		case "__UNPARTITIONED__":
			return "", nil, false, fmt.Errorf("%w: the __UNPARTITIONED__ partition has no filter", ErrPartitionQuery)
		}

		p := listedPartition{row: pk.Row}

		if unit == UnitRange {
			n, err := strconv.ParseInt(label, 10, 64)
			if err != nil {
				return "", nil, false, fmt.Errorf("%w: %q is not an integer range's start", ErrPartitionQuery, label)
			}

			p.num = n
			parts = append(parts, p)

			continue
		}

		u, at, ok := parsePartitionLabel(label)
		if !ok || (unit != UnitUnknown && u != unit) {
			return "", nil, false, fmt.Errorf("%w: %q is not a partition of %s", ErrPartitionQuery, label, col.Name)
		}

		unit, p.start = u, at
		parts = append(parts, p)
	}

	return unit, parts, null, nil
}

// partitionLayouts are the label layouts partitionLabelSQL writes, by
// unit.
var partitionLayouts = []struct {
	unit   PartitionUnit
	layout string
}{
	{UnitHour, "2006-01-02 15:04"},
	{UnitDay, time.DateOnly},
	{UnitMonth, "2006-01"},
	{UnitYear, "2006"},
}

// parsePartitionLabel reads a time partition's label: its unit and start.
func parsePartitionLabel(label string) (PartitionUnit, time.Time, bool) {
	for _, l := range partitionLayouts {
		if len(label) != len(l.layout) {
			continue
		}

		if at, err := time.Parse(l.layout, label); err == nil {
			return l.unit, at, true
		}
	}

	return UnitUnknown, time.Time{}, false
}

// partitionTerms is the filter of parts, in listing order.
func partitionTerms(col PartitionColumn, unit PartitionUnit, name string, parts []listedPartition) (string, error) {
	if unit == UnitRange && col.Interval <= 0 {
		return "", fmt.Errorf("%w: the width of %s's integer ranges is unknown", ErrPartitionQuery, col.Name)
	}

	runs := partitionRuns(parts)
	lit := func(p listedPartition) string { return partitionLiteral(col, unit, p) }

	if exactPartitions(col, unit) {
		return exactTerms(name, runs, lit)
	}

	if len(runs) > MaxPartitionTerms {
		return "", fmt.Errorf("%w: %d runs of partitions, over %d", ErrPartitionQuery, len(runs), MaxPartitionTerms)
	}

	terms := make([]string, len(runs))

	for i, r := range runs {
		// Newest first: the run starts at its last row and ends where its
		// first row's partition ends.
		end := nextPartition(col, unit, r[0])
		terms[i] = name + " >= " + lit(r[len(r)-1]) + " AND " + name + " < " + lit(end)
	}

	if len(terms) == 1 {
		return terms[0], nil
	}

	return "(" + strings.Join(terms, ") OR (") + ")", nil
}

// exactTerms filters runs of a column that holds only partition starts:
// = for one partition, BETWEEN for each run of several, and one IN for
// the partitions on their own, joined with OR in listing order. Each
// value of the IN and each BETWEEN counts toward MaxPartitionTerms.
func exactTerms(name string, runs [][]listedPartition, lit func(listedPartition) string) (string, error) {
	var (
		terms  []string
		single []string
		at     = -1 // where the IN goes among terms
		n      int
	)

	for _, r := range runs {
		if len(r) == 1 {
			if at < 0 {
				at = len(terms)
			}

			single = append(single, lit(r[0]))
			n++

			continue
		}

		terms = append(terms, name+" BETWEEN "+lit(r[len(r)-1])+" AND "+lit(r[0]))
		n++
	}

	if n > MaxPartitionTerms {
		return "", fmt.Errorf("%w: %d partitions and runs apart from each other, over %d", ErrPartitionQuery, n, MaxPartitionTerms)
	}

	switch len(single) {
	case 0:
	case 1:
		terms = slices.Insert(terms, at, name+" = "+single[0])
	default:
		terms = slices.Insert(terms, at, name+" IN ("+strings.Join(single, ", ")+")")
	}

	return strings.Join(terms, " OR "), nil
}

// partitionRuns splits parts (by row) into runs of rows that follow each
// other.
func partitionRuns(parts []listedPartition) [][]listedPartition {
	var runs [][]listedPartition

	for i, p := range parts {
		if i > 0 && p.row == parts[i-1].row+1 {
			runs[len(runs)-1] = append(runs[len(runs)-1], p)

			continue
		}

		runs = append(runs, []listedPartition{p})
	}

	return runs
}

// exactPartitions reports whether col holds only partition starts, so
// = and IN keep whole partitions: a DATE column split by day, the
// ingestion-time pseudo-columns, or integer ranges of width 1.
func exactPartitions(col PartitionColumn, unit PartitionUnit) bool {
	switch {
	case strings.EqualFold(col.Name, ingestionTime), strings.EqualFold(col.Name, "_PARTITIONDATE"):
		return true
	case unit == UnitRange:
		return col.Interval == 1
	default:
		return unit == UnitDay && col.Type == "DATE"
	}
}

// nextPartition is the partition after p: where p ends. An integer
// range's last partition ends at the range's end, past which values are
// unpartitioned.
func nextPartition(col PartitionColumn, unit PartitionUnit, p listedPartition) listedPartition {
	switch unit {
	case UnitRange:
		p.num += col.Interval
		if col.End > p.num-col.Interval && col.End < p.num {
			p.num = col.End
		}
	case UnitHour:
		p.start = p.start.Add(time.Hour)
	case UnitMonth:
		p.start = p.start.AddDate(0, 1, 0)
	case UnitYear:
		p.start = p.start.AddDate(1, 0, 0)
	default:
		p.start = p.start.AddDate(0, 0, 1)
	}

	return p
}

// partitionLiteral is p's start as a literal of col's type: an integer,
// a string a DATE (or unknown) column compares with, or a TIMESTAMP or
// DATETIME literal.
func partitionLiteral(col PartitionColumn, unit PartitionUnit, p listedPartition) string {
	if unit == UnitRange {
		return strconv.FormatInt(p.num, 10)
	}

	layout := time.DateOnly
	if unit == UnitHour {
		layout = time.DateTime
	}

	s := "'" + p.start.Format(layout) + "'"

	switch typ := col.Type; {
	case strings.EqualFold(col.Name, ingestionTime):
		return "TIMESTAMP " + s
	case typ == "TIMESTAMP", typ == "DATETIME":
		return typ + " " + s
	default:
		return s
	}
}

// filterIdent is a column name for a filter: quoted, so a reserved word
// such as range reads as a name, except the pseudo-columns
// (_PARTITIONTIME, _PARTITIONDATE), which must stay bare.
func filterIdent(name string) string {
	if pseudoColumn.MatchString(name) {
		return name
	}

	return quoteIdent(name)
}

var pseudoColumn = regexp.MustCompile(`(?i)^_PARTITION(TIME|DATE)$`)

// partitionQueryLimit is the LIMIT of a new query, as the explorer's
// Query template has.
const partitionQueryLimit = 1000

// PartitionQuerySQL is a new query of table's rows that where keeps.
func PartitionQuerySQL(table bq.TableRef, where string) string {
	//nolint:unqueryvet // a template for the user to edit, as the explorer's Query is
	return fmt.Sprintf("SELECT *\nFROM %s\nWHERE %s\nLIMIT %d;", table.SQL(), where, partitionQueryLimit)
}

// selectStarStatement is a statement that only reads a whole table:
// SELECT * FROM table, and maybe a LIMIT and a semicolon.
var selectStarStatement = regexp.MustCompile(`(?is)^\s*SELECT\s+\*\s+FROM\s+(\S+?)(\s+LIMIT\s+\d+)?\s*;?\s*$`)

// AddPartitionWhere places where into stmt when stmt only reads table
// (SELECT * FROM table, with or without a LIMIT, as the explorer's Query
// writes it): it returns the byte offset in stmt to insert at, after the
// table name, and the text to insert. defaultProject completes a
// dataset.table name. ok is false for any other statement.
func AddPartitionWhere(stmt string, table bq.TableRef, defaultProject, where string) (int, string, bool) {
	m := selectStarStatement.FindStringSubmatchIndex(stmt)
	if m == nil {
		return 0, "", false
	}

	ref, err := bq.ParseTableRef(stmt[m[2]:m[3]], defaultProject)
	if err != nil || ref != table {
		return 0, "", false
	}

	sep := " "
	if strings.Contains(strings.TrimSpace(stmt), "\n") {
		sep = "\n"
	}

	return m[3], sep + "WHERE " + where, true
}
