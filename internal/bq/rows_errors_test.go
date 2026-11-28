package bq

import (
	"errors"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// TestDecodeRowsErrorText pins the error text of cell-count mismatches in
// rows and nested records.
func TestDecodeRowsErrorText(t *testing.T) {
	fields := []*bigquery.TableFieldSchema{
		{Name: "id", Type: "INTEGER"},
		{Name: "rec", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{
			{Name: "a", Type: "STRING"},
			{Name: "b", Type: "STRING"},
		}},
	}

	cases := []struct {
		row  *bigquery.TableRow
		want string
	}{
		{&bigquery.TableRow{F: []*bigquery.TableCell{{V: "1"}}}, "row 1: bq: row does not match schema: 1 cells for 2 fields"},
		{
			&bigquery.TableRow{F: []*bigquery.TableCell{{V: "1"}, {V: map[string]any{"f": []any{map[string]any{"v": "x"}}}}}},
			"row 1: rec: bq: row does not match schema: 1 cells for 2 fields",
		},
		{&bigquery.TableRow{F: []*bigquery.TableCell{{V: "x"}, {V: nil}}}, `row 1: id: bq: row does not match schema: INT64 "x"`},
	}

	good := &bigquery.TableRow{F: []*bigquery.TableCell{{V: "7"}, {V: map[string]any{"f": []any{map[string]any{"v": "x"}, "y"}}}}}

	for _, c := range cases {
		_, err := DecodeRows(fields, []*bigquery.TableRow{good, c.row})
		if !errors.Is(err, ErrBadRow) || err.Error() != c.want {
			t.Errorf("err = %v, want %q", err, c.want)
		}
	}

	rows, err := DecodeRows(fields, []*bigquery.TableRow{good})
	if err != nil || len(rows) != 1 || rows[0][0] != int64(7) {
		t.Fatalf("good row = %v, %v", rows, err)
	}

	if rec, ok := rows[0][1].([]any); !ok || len(rec) != 2 || rec[0] != "x" || rec[1] != "y" {
		t.Fatalf("record = %#v", rows[0][1])
	}
}
