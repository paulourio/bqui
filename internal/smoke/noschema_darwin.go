//go:build darwin

package smoke

import (
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

// noSchemaResult captures the inspector on a table without a schema (an
// empty public table that never got one).
type noSchemaResult struct {
	SchemaEnabled bool
	EmptyText     string
	EmptyShown    bool

	State       app.RunState
	Note        string
	NoteQuiet   bool
	PreviewText string
	Shot, Err   string
}

func noSchemaFlow(s *ui.Shell, dir string) noSchemaResult {
	var r noSchemaResult

	info := app.ObjectInfo{
		Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "america_health_rankings", Name: "america_health_rankings",
	}

	onMain(func() { s.Inspector.Show(info) })

	if !waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == info.Name && s.Inspector.TableLoaded() }) {
		r.Err = "america_health_rankings did not load"

		return r
	}

	onMain(func() {
		r.SchemaEnabled = s.Inspector.SegmentEnabled(0)
		s.Inspector.SelectSegment(0)
		r.EmptyText, r.EmptyShown = s.Inspector.SchemaEmptyText()
		s.Inspector.SelectSegment(2)
	})

	preview := s.Inspector.PreviewPane()

	waitMain(runTimeout, func() bool {
		run := preview.Current()

		st := app.RunRunning
		if run != nil {
			st = run.Snapshot().State
		}

		return st != app.RunRunning && st != app.RunFetching
	})

	// The pane applies the final update on the main loop.
	onMain(func() { layoutWindow(s.Window) })
	pumpMainLoop()

	onMain(func() {
		if run := preview.Current(); run != nil {
			r.State = run.Snapshot().State
		}

		r.Note, r.NoteQuiet = preview.NoteShown()
		r.PreviewText = preview.StatusText()

		r.Shot = "inspector-no-schema.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		s.Inspector.SelectSegment(0) // as attrFlow left it
	})

	return r
}

func noSchemaChecks(rep *Report, r noSchemaResult) {
	rep.check("inspector-no-schema-tab", r.Err == "" && r.SchemaEnabled && r.EmptyShown && r.EmptyText == "This table has no columns.",
		"schema tab enabled %v, note %q shown %v %s", r.SchemaEnabled, r.EmptyText, r.EmptyShown, r.Err)
	rep.check("preview-no-schema", r.Err == "" && r.State == app.RunDone && r.NoteQuiet && r.Note == app.NoteEmptyNoSchema &&
		!strings.HasPrefix(r.PreviewText, "✕") && !strings.HasPrefix(r.Shot, "✕"),
		"state %v, note %q (quiet %v), status %q, %s", r.State, r.Note, r.NoteQuiet, r.PreviewText, r.Shot)
}
