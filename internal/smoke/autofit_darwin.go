//go:build darwin

package smoke

import (
	"fmt"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

// autofitResult compares every auto-fitted column of the app's grids with
// a fresh fit of the same column.
type autofitResult struct {
	Columns  map[string]int // grid → auto-fitted columns
	Rows     map[string]int // grid → rows
	Mismatch []string       // "grid.column shown≠fit"
	UserW    float64        // History's user column (fixed at 160 before)
}

func autofitFlow(s *ui.Shell) autofitResult {
	r := autofitResult{Columns: map[string]int{}, Rows: map[string]int{}}

	// Preview a table, so the preview grid has columns to check.
	info := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"}
	onMain(func() { s.Inspector.Show(info) })
	waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == info.Name && s.Inspector.TableLoaded() })
	onMain(func() { s.Inspector.SelectSegment(2) })

	preview := s.Inspector.PreviewPane()
	waitMain(runTimeout, func() bool {
		run := preview.Current()

		return run != nil && run.Snapshot().State == app.RunDone
	})

	// Queued fits run on the main loop.
	pumpMainLoop()

	onMain(func() {
		grids := []struct {
			name string
			t    *appkit.Table
		}{
			{"Results", s.Results.Table},
			{"Preview", s.Inspector.PreviewPane().Table},
			{"History", s.History.Table},
			{"Runs", s.Runs.Table},
		}

		for _, g := range grids {
			ids := g.t.AutoFitColumns()
			r.Columns[g.name], r.Rows[g.name] = len(ids), g.t.Rows()

			for _, id := range ids {
				if shown, fit := g.t.ColumnWidth(id), g.t.FitWidth(id); shown != fit {
					r.Mismatch = append(r.Mismatch, fmt.Sprintf("%s.%s %.1f≠%.1f", g.name, id, shown, fit))
				}
			}
		}

		r.UserW = s.History.Table.ColumnWidth("user")
	})

	return r
}

func autofitChecks(rep *Report, r autofitResult) {
	rep.check("tables-autofit", len(r.Mismatch) == 0 && r.Columns["Results"] > 0 && r.Columns["Preview"] > 0 && r.Columns["History"] > 0 &&
		r.Rows["History"] > 0 && r.UserW > 0 && r.UserW != 160,
		"columns %v, rows %v, History user %.1f, mismatches [%s]", r.Columns, r.Rows, r.UserW, strings.Join(r.Mismatch, ", "))
}
