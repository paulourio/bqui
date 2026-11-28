package smoke

import (
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/ui"
)

// refreshResult is the status line after Refresh Metadata.
type refreshResult struct {
	table, all string
}

// refreshFlow refreshes one table's metadata, then all of it, the way the
// explorer's Refresh Metadata and View > Refresh All Table Metadata do.
func refreshFlow(s *ui.Shell) refreshResult {
	var r refreshResult

	info := app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "samples", Name: "shakespeare"}
	done := func() bool {
		st := s.Status()

		return strings.HasPrefix(st, "Metadata refreshed") || strings.HasPrefix(st, "Could not refresh")
	}

	onMain(func() { s.RefreshMetadata(info) })
	waitMain(loadTimeout, done)
	onMain(func() { r.table = s.Status() })

	onMain(s.RefreshAllMetadata)
	waitMain(loadTimeout, done)
	onMain(func() { r.all = s.Status() })

	return r
}

func refreshChecks(rep *Report, r refreshResult) {
	rep.check("refresh-table-metadata", strings.HasPrefix(r.table, "Metadata refreshed"), "status %q", r.table)
	rep.check("refresh-all-metadata", strings.HasPrefix(r.all, "Metadata refreshed"), "status %q", r.all)
}
