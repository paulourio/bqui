package smoke

import (
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/ui"
)

// refreshResult is the outcome of Refresh Metadata.
type refreshResult struct {
	table, all string
}

// refreshFlow refreshes one table's metadata, then all of it, the way the
// explorer's Refresh Metadata and View > Refresh All Table Metadata do. It
// reads each outcome from the shell, not the status line, which a late
// update from an earlier phase may overwrite.
func refreshFlow(s *ui.Shell) refreshResult {
	var r refreshResult

	info := app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "samples", Name: "shakespeare"}
	refresh := func(start func()) string {
		var before uint64

		onMain(func() { before, _ = s.LastRefresh(); start() })

		var msg string

		waitMain(loadTimeout, func() bool {
			n, m := s.LastRefresh()
			msg = m

			return n > before
		})

		return msg
	}

	r.table = refresh(func() { s.RefreshMetadata(info) })
	r.all = refresh(s.RefreshAllMetadata)

	return r
}

func refreshChecks(rep *Report, r refreshResult) {
	rep.check("refresh-table-metadata", strings.HasPrefix(r.table, "Metadata refreshed"), "status %q", r.table)
	rep.check("refresh-all-metadata", strings.HasPrefix(r.all, "Metadata refreshed"), "status %q", r.all)
}
