//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// TestHistoryJobMenuSQLItems checks History's job-document items: present
// for a job with SQL, absent for one without (a load job, the control).
func TestHistoryJobMenuSQLItems(t *testing.T) {
	onMain(t, func() {
		s := newTablesShell(t)
		defer objc.Msg(s.Window, "close")

		sqlItems := []string{"Open Job SQL", "Save Job SQL to Workbook", "Copy SQL"}
		ref := bq.JobRef{Project: "p", Location: "US", JobID: "job_1"}

		withSQL := menuTitles(s.History.jobMenu(app.JobRow{Ref: ref, Type: "QUERY", State: "done", SQL: "SELECT 1"}))
		for _, it := range sqlItems {
			if !slices.Contains(withSQL, it) {
				t.Errorf("job with SQL lacks %q: %q", it, withSQL)
			}
		}

		for _, sql := range []string{"", " \n"} {
			without := menuTitles(s.History.jobMenu(app.JobRow{Ref: ref, Type: "LOAD", State: "done", SQL: sql}))
			for _, it := range sqlItems {
				if slices.Contains(without, it) {
					t.Errorf("job with SQL %q offers %q: %q", sql, it, without)
				}
			}

			if !slices.Contains(without, "Copy Job ID") {
				t.Errorf("job without SQL lost its other items: %q", without)
			}
		}
	})
}
