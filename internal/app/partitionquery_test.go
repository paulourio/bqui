package app

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/formatter"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// picks makes picks from "row:label" pairs.
func picks(pairs ...string) []PartitionPick {
	out := make([]PartitionPick, len(pairs))

	for i, p := range pairs {
		row, label, _ := strings.Cut(p, ":")
		n, _ := strconv.ParseInt(row, 10, 64)
		out[i] = PartitionPick{Row: n, Label: label}
	}

	return out
}

func TestPartitionWhere(t *testing.T) {
	t.Parallel()

	dateDay := PartitionColumn{Name: "dt", Type: "DATE", Unit: UnitDay}
	tsDay := PartitionColumn{Name: "created_at", Type: "TIMESTAMP", Unit: UnitDay}

	cases := []struct {
		name  string
		col   PartitionColumn
		picks []PartitionPick
		want  string
	}{
		{"one day", dateDay, picks("3:2026-12-07"), "dt = '2026-12-07'"},
		// Rows that follow each other in the listing, in any order and
		// whatever dates lie between them.
		{"run", dateDay, picks("2:2026-12-08", "1:2026-12-09", "3:2026-12-05"), "dt BETWEEN '2026-12-05' AND '2026-12-09'"},
		{"apart", dateDay, picks("1:2026-12-09", "3:2026-12-07", "5:2026-12-03"), "dt IN ('2026-12-09', '2026-12-07', '2026-12-03')"},
		// A run among single partitions keeps its BETWEEN, in listing order.
		{
			"runs and singles", dateDay, picks("0:2026-12-10", "2:2026-12-08", "3:2026-12-07", "5:2026-12-03"),
			"dt IN ('2026-12-10', '2026-12-03') OR dt BETWEEN '2026-12-07' AND '2026-12-08'",
		},
		{
			"two runs", dateDay, picks("0:2026-12-10", "1:2026-12-09", "3:2026-12-07", "4:2026-12-06"),
			"dt BETWEEN '2026-12-09' AND '2026-12-10' OR dt BETWEEN '2026-12-06' AND '2026-12-07'",
		},
		{"null alone", dateDay, picks("0:__NULL__"), "dt IS NULL"},
		{"null and a day", dateDay, picks("0:__NULL__", "1:2026-12-09"), "dt = '2026-12-09' OR dt IS NULL"},
		// A TIMESTAMP or DATETIME column split by day is filtered by its
		// DATE, which holds only the partition starts.
		{"timestamp day", tsDay, picks("0:2026-12-10"), "DATE(created_at) = '2026-12-10'"},
		{
			"timestamp runs", tsDay, picks("0:2026-12-10", "1:2026-12-09", "5:2026-12-01"),
			"DATE(created_at) BETWEEN '2026-12-09' AND '2026-12-10' OR DATE(created_at) = '2026-12-01'",
		},
		{
			"timestamp apart", tsDay, picks("0:2026-12-10", "2:2026-12-08", "3:2026-12-07", "6:2026-12-03", "8:2026-12-01"),
			"DATE(created_at) IN ('2026-12-10', '2026-12-03', '2026-12-01') OR " +
				"DATE(created_at) BETWEEN '2026-12-07' AND '2026-12-08'",
		},
		{
			"datetime day and null",
			PartitionColumn{Name: "ts", Type: "DATETIME", Unit: UnitDay},
			picks("0:__NULL__", "2:2026-12-09", "4:2026-12-07"),
			"DATE(ts) IN ('2026-12-09', '2026-12-07') OR ts IS NULL",
		},
		{
			"hours",
			PartitionColumn{Name: "ts", Type: "DATETIME", Unit: UnitHour},
			picks("0:2026-12-10 23:00", "1:2026-12-10 22:00"),
			"ts >= DATETIME '2026-12-10 22:00:00' AND ts < DATETIME '2026-12-11 00:00:00'",
		},
		{
			"months of dates",
			PartitionColumn{Name: "d", Type: "DATE", Unit: UnitMonth},
			picks("0:2026-12"),
			"d >= '2026-12-01' AND d < '2027-01-01'",
		},
		{
			"years",
			PartitionColumn{Name: "d", Type: "DATE", Unit: UnitYear},
			picks("0:2026"),
			"d >= '2026-01-01' AND d < '2027-01-01'",
		},
		// Ingestion time holds only the starts; its pseudo-column stays bare.
		{
			"ingestion",
			PartitionColumn{Name: "_PARTITIONTIME", Type: "TIMESTAMP", Unit: UnitDay},
			picks("0:2026-12-10", "1:2026-12-09"),
			"_PARTITIONTIME BETWEEN TIMESTAMP '2026-12-09' AND TIMESTAMP '2026-12-10'",
		},
		{
			"range",
			PartitionColumn{Name: "id", Type: "INT64", Unit: UnitRange, Interval: 10, End: 200},
			picks("0:30", "1:20", "3:0"),
			"(id >= 20 AND id < 40) OR (id >= 0 AND id < 10)",
		},
		// The last range ends at the range's end: past it is unpartitioned.
		{
			"range end",
			PartitionColumn{Name: "id", Type: "INT64", Unit: UnitRange, Interval: 10, End: 105},
			picks("0:100"),
			"id >= 100 AND id < 105",
		},
		{
			"range of 1",
			PartitionColumn{Name: "id", Type: "INT64", Unit: UnitRange, Interval: 1, End: 100},
			picks("0:30", "2:28"),
			"id IN (30, 28)",
		},
		// A reserved word is a name once quoted.
		{"reserved word", PartitionColumn{Name: "range", Type: "DATE", Unit: UnitDay}, picks("0:2026-12-10"), "`range` = '2026-12-10'"},
		// A plain name is written as it is, in its case; only a name that
		// needs it is quoted.
		{"plain name", PartitionColumn{Name: "Event_Time", Type: "TIMESTAMP", Unit: UnitDay}, picks("0:2026-12-10"), "DATE(Event_Time) = '2026-12-10'"},
		{"reserved time column", PartitionColumn{Name: "at", Type: "TIMESTAMP", Unit: UnitDay}, picks("0:2026-12-10"), "DATE(`at`) = '2026-12-10'"},
		// A copy's listing: unit from the label, type from partition_type.
		{"copy", PartitionColumn{Name: "event date", Type: "DATE"}, picks("0:2026-12-10"), "`event date` = '2026-12-10'"},
		{
			"copy hourly",
			PartitionColumn{Name: "ts", Type: "TIMESTAMP"},
			picks("0:2026-12-10 13:00"),
			"ts >= TIMESTAMP '2026-12-10 13:00:00' AND ts < TIMESTAMP '2026-12-10 14:00:00'",
		},
		{"copy daily", PartitionColumn{Name: "ts", Type: "TIMESTAMP"}, picks("0:2026-12-10"), "DATE(ts) = '2026-12-10'"},
		// Without a type, a day is still one DATE, whatever the column holds.
		{"copy of unknown type", PartitionColumn{Name: "d"}, picks("0:2026-12-10"), "DATE(d) = '2026-12-10'"},
		{"copy of unknown type, months", PartitionColumn{Name: "d"}, picks("0:2026-12"), "d >= '2026-12-01' AND d < '2027-01-01'"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := PartitionWhere(tc.col, tc.picks)
			if err != nil || got != tc.want {
				t.Errorf("got %q, %v\nwant %q", got, err, tc.want)
			}
		})
	}
}

func TestPartitionWhereRefuses(t *testing.T) {
	t.Parallel()

	many := func(n int, gap int64) []PartitionPick {
		out := make([]PartitionPick, n)
		for i := range out {
			out[i] = PartitionPick{Row: int64(i) * gap, Label: strconv.Itoa(1000 - i)}
		}

		return out
	}

	exact := PartitionColumn{Name: "id", Type: "INT64", Unit: UnitRange, Interval: 1, End: 2000}
	wide := PartitionColumn{Name: "id", Type: "INT64", Unit: UnitRange, Interval: 5, End: 2000}

	cases := []struct {
		name  string
		col   PartitionColumn
		picks []PartitionPick
		want  string
	}{
		{"none", exact, nil, "no partition"},
		{"unpartitioned", exact, picks("0:__UNPARTITIONED__"), "__UNPARTITIONED__"},
		{"not a date", PartitionColumn{Name: "d", Unit: UnitDay}, picks("0:2026-12"), "is not a partition"},
		{"units mixed", PartitionColumn{Name: "d"}, picks("0:2026-12-10", "1:2026-12"), "is not a partition"},
		{"unknown width", PartitionColumn{Name: "id", Type: "INT64"}, picks("0:30"), "width"},
		{"too many values", exact, many(MaxPartitionTerms+1, 2), "over 500"},
		{"too many runs", wide, many(MaxPartitionTerms+1, 2), "over 500"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := PartitionWhere(tc.col, tc.picks)
			if !errors.Is(err, ErrPartitionQuery) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %q, %v; want an error naming %q", got, err, tc.want)
			}
		})
	}

	// Just under the bound, and a long run, which BETWEEN covers whole.
	if _, err := PartitionWhere(exact, many(MaxPartitionTerms, 2)); err != nil {
		t.Errorf("at the bound: %v", err)
	}

	if got, err := PartitionWhere(exact, many(MaxPartitionRows, 1)); err != nil || got != "id BETWEEN -8999 AND 1000" {
		t.Errorf("a long run: %q, %v", got, err)
	}

	// All but one of a long listing: two runs, two terms.
	all := many(MaxPartitionRows, 1)
	if got, err := PartitionWhere(exact, append(all[:10], all[11:]...)); err != nil ||
		got != "id BETWEEN 991 AND 1000 OR id BETWEEN -8999 AND 989" {
		t.Errorf("a long selection with a gap: %q, %v", got, err)
	}
}

func TestPartitionQuerySource(t *testing.T) {
	t.Parallel()

	view := &bigquery.Table{Type: "VIEW", Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "Created_At", Type: "TIMESTAMP"},
	}}}
	shown := fakeRef("v")
	base := PartitionTarget{Table: fakeRef("events"), Unit: UnitDay, Column: "created_at", ColumnType: "DATE", Readable: true}

	// A view with the column is queried itself, with its column's type.
	ref, col, err := PartitionQuerySource(shown, view, base, PartitionColumn{})
	if err != nil || ref != shown || col != (PartitionColumn{Name: "Created_At", Type: "TIMESTAMP", Unit: UnitDay}) {
		t.Errorf("view with the column: %v %+v %v", ref, col, err)
	}

	// Without it, the base table, when readable.
	other := base
	other.Column = "day"

	if ref, _, err = PartitionQuerySource(shown, view, other, PartitionColumn{}); err != nil || ref != base.Table {
		t.Errorf("view without the column: %v %v", ref, err)
	}

	other.Readable = false
	if _, _, err = PartitionQuerySource(shown, view, other, PartitionColumn{}); !errors.Is(err, ErrPartitionQuery) {
		t.Errorf("unreadable base without the column: %v", err)
	}

	// An unreadable base table's column comes from the copy's listing.
	hidden := PartitionTarget{Table: bq.TableRef{Project: "p", Dataset: "secret", Table: "t"}}

	ref, col, err = PartitionQuerySource(shown, view, hidden, PartitionColumn{Name: "created_at", Type: "TIMESTAMP"})
	if err != nil || ref != shown || col.Name != "Created_At" || col.Unit != UnitUnknown {
		t.Errorf("from the copy: %v %+v %v", ref, col, err)
	}

	if _, _, err := PartitionQuerySource(shown, view, hidden, PartitionColumn{}); !errors.Is(err, ErrPartitionQuery) {
		t.Errorf("no column named anywhere: %v", err)
	}

	// A table is queried itself.
	table := &bigquery.Table{Type: "TABLE"}
	if ref, col, err := PartitionQuerySource(base.Table, table, base, PartitionColumn{}); err != nil || ref != base.Table ||
		col.Type != "DATE" {
		t.Errorf("table: %v %+v %v", ref, col, err)
	}
}

func TestAddPartitionWhere(t *testing.T) {
	t.Parallel()

	table := bq.TableRef{Project: "p", Dataset: "d", Table: "t"}
	where := "dt = '2026-12-10'"

	// The edited statement is formatted, keeping its blanks around it and
	// its semicolon.
	cases := []struct {
		stmt, want string // want "" when the statement is not one to edit
	}{
		{"SELECT *\nFROM `p.d.t`\nLIMIT 1000;", "SELECT *\n  FROM `p.d.t`\n WHERE dt = '2026-12-10'\n LIMIT 1000;"},
		{"select * from `p`.d.`t`", "SELECT *\n  FROM `p`.d.`t`\n WHERE dt = '2026-12-10'"},
		{"SELECT * FROM d.t;", "SELECT *\n  FROM d.t\n WHERE dt = '2026-12-10';"},
		{"\nSELECT * FROM `p.d.t` LIMIT 10 ;\n", "\nSELECT *\n  FROM `p.d.t`\n WHERE dt = '2026-12-10'\n LIMIT 10;\n"},
		{"SELECT * FROM `p.d.other`", ""},
		{"SELECT a FROM `p.d.t`", ""},
		{"SELECT * FROM `p.d.t` WHERE x = 1", ""},
		{"SELECT * FROM `p.d.t` AS t", ""},
		{"-- note\nSELECT * FROM `p.d.t`", ""},
	}

	for _, tc := range cases {
		got, ok := AddPartitionWhere(tc.stmt, table, "p", where, nil)

		switch {
		case tc.want == "" && ok:
			t.Errorf("%q: edited to %q", tc.stmt, got)
		case tc.want != "" && (!ok || got != tc.want):
			t.Errorf("%q: got %v %q, want %q", tc.stmt, ok, got, tc.want)
		}
	}

	// A filter bqfmt cannot parse goes in as it is.
	//nolint:unqueryvet // the statement Query Partitions edits
	if got, ok := AddPartitionWhere("SELECT * FROM `p.d.t`;", table, "p", "dt = (", nil); !ok ||
		got != "SELECT * FROM `p.d.t` WHERE dt = (;" {
		t.Errorf("unformattable: %v %q", ok, got)
	}
}

func TestPartitionQuerySQL(t *testing.T) {
	t.Parallel()

	table := bq.TableRef{Project: "p", Dataset: "d", Table: "t"}
	where, err := PartitionWhere(PartitionColumn{Name: "ts", Type: "TIMESTAMP", Unit: UnitDay},
		picks("0:2026-12-10", "1:2026-12-09", "3:2026-12-07", "5:2026-12-05"))
	if err != nil {
		t.Fatal(err)
	}

	//nolint:unqueryvet // the query Query Partitions writes
	want := "SELECT *\n  FROM `p.d.t`\n WHERE DATE(ts) BETWEEN '2026-12-09' AND '2026-12-10'\n" +
		"    OR DATE(ts) IN ('2026-12-07', '2026-12-05')\n LIMIT 1000;"
	if got := PartitionQuerySQL(table, where, nil); got != want {
		t.Errorf("new query =\n%s\nwant\n%s", got, want)
	}

	// bqfmt keeps a plain name's case and a quoted name's quotes.
	for where, want := range map[string]string{
		"DATE(Event_Time) = '2026-12-10'": " WHERE DATE(Event_Time) = '2026-12-10'\n",
		"DATE(`at`) = '2026-12-10'":       " WHERE DATE(`at`) = '2026-12-10'\n",
	} {
		if got := PartitionQuerySQL(table, where, nil); !strings.Contains(got, want) {
			t.Errorf("%s: got %q", where, got)
		}
	}

	// The user's format settings apply.
	opts := formatter.DefaultPrintOptions()
	opts.KeywordStyle = formatter.LowerCase

	//nolint:unqueryvet // the query Query Partitions writes
	if got := PartitionQuerySQL(table, "dt = '2026-12-10'", opts); !strings.HasPrefix(got, "select *\n") ||
		!strings.Contains(got, " where dt = '2026-12-10'") {
		t.Errorf("lower-case keywords: %q", got)
	}
}
