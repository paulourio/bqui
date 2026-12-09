package smoke

import (
	"strings"

	"github.com/paulourio/bqui/internal/ui"
)

// infoSchemaRefreshFlow runs the F1 palette's Refresh Metadata from
// INFORMATION_SCHEMA the way the palette does: the page runs the Monaco
// action, which asks the app to refresh. The smoke run is offline, so the
// refresh ends at once with the offline message; the flow proves the page,
// the app message and the shell's outcome are wired together. The loaded
// tables need a live project, which the smoke run does not have.
func infoSchemaRefreshFlow(s *ui.Shell) string {
	var before uint64

	onMain(func() { before, _ = s.LastRefresh(); s.Editor.Action("bqui.refreshInformationSchema") })

	var msg string

	waitMain(loadTimeout, func() bool {
		n, m := s.LastRefresh()
		msg = m

		return n > before
	})

	return msg
}

func infoSchemaRefreshChecks(rep *Report, msg string) {
	rep.check("info-schema-refresh", strings.Contains(msg, "needs the BigQuery API and a billing project"), "status %q", msg)
}
