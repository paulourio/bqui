//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
)

// A page the table asked for extends the rows (no refit); anything else
// replaces them (a reload refits).
func TestHistoryRowsAppended(t *testing.T) {
	page := func(from, n int) []app.JobRow {
		var rows []app.JobRow
		for i := from; i < from+n; i++ {
			rows = append(rows, app.JobRow{Ref: bq.JobRef{Project: "p", JobID: "job_" + string(rune('a'+i%26)) + string(rune('a'+i/26))}})
		}

		return rows
	}

	first := page(0, 1)[0].Ref
	cases := []struct {
		name  string
		prev  int
		first bq.JobRef
		rows  []app.JobRow
		asked bool
		want  bool
	}{
		{"next page", 50, first, page(0, 100), true, true},
		{"control: same rows, not asked (scope reload)", 50, first, page(0, 100), false, false},
		{"reload to a new first page", 50, first, page(5, 100), true, false},
		{"fewer rows (filter)", 50, first, page(0, 20), true, false},
		{"first load", 0, bq.JobRef{}, page(0, 50), true, false},
	}

	for _, c := range cases {
		if got := rowsAppended(c.prev, c.first, c.rows, c.asked); got != c.want {
			t.Errorf("%s: appended = %v, want %v", c.name, got, c.want)
		}
	}
}
