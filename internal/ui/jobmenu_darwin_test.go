//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// TestHistoryJobMenuSQLItems checks History's SQL items (Open Job, Copy
// SQL): present for a job with SQL, absent for one without (a load job,
// the control). The read-only job document's items are gone.
func TestHistoryJobMenuSQLItems(t *testing.T) {
	onMain(t, func() {
		s := newTablesShell(t)
		defer objc.Msg(s.Window, "close")

		sqlItems := []string{openJobTitle, "Copy SQL"}

		for _, gone := range []string{"Open Job SQL", "Save Job SQL to Workbook"} {
			ref := bq.JobRef{Project: "p", Location: "US", JobID: "job_0"}
			if slices.Contains(menuTitles(s.History.jobMenu(app.JobRow{Ref: ref, Type: "QUERY", SQL: "SELECT 1"})), gone) {
				t.Errorf("History still offers %q", gone)
			}
		}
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
