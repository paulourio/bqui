//go:build darwin

package ui

import (
	"log/slog"
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// The slow-show log describes the largest SQL row by its size, never its
// text.
func TestDetailsShape(t *testing.T) {
	sql := "SELECT a,\n  b\nFROM t"
	sections := []app.Section{
		{Title: "Job information", Rows: []app.Detail{{Key: "Job ID", Value: "p:US.j"}, {Key: "User", Value: "u"}}},
		{Title: "Query", Rows: []app.Detail{
			{Key: "SQL", Value: "SELECT 1", SQL: app.HighlightSQL("SELECT 1")},
			{Key: "SQL", Value: sql, SQL: app.HighlightSQL(sql)},
		}},
	}

	got := map[string]int64{}

	for _, a := range detailsShape(sections) {
		if a.Value.Kind() != slog.KindInt64 {
			t.Fatalf("%s is %v, not a count", a.Key, a.Value.Kind())
		}

		got[a.Key] = a.Value.Int64()
	}

	want := map[string]int64{
		"detail_rows": 4, "sql_rows": 2, "sql_bytes": int64(len(sql)), "sql_lines": 3,
		"sql_longest_line": int64(len("SELECT a,\n")), "sql_spans": int64(len(app.HighlightSQL(sql))),
	}

	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %d, want %d", k, got[k], v)
		}
	}

	// Control: no SQL row.
	for _, a := range detailsShape(sections[:1]) {
		if a.Key == "sql_rows" && a.Value.Int64() != 0 {
			t.Errorf("without SQL: sql_rows %d", a.Value.Int64())
		}
	}
}
