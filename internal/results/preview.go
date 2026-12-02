package results

// Preview sizes: [ui.preview] rows, how many rows a table or view preview
// shows. Previews stop there (Grid.SetMaxRows).
const (
	DefaultPreviewRows = 128
	MinPreviewRows     = 1
	// MaxPreviewRows is one fetch window of a query's results (10,000
	// rows, app.DefaultFetchWindow): a preview is a first look, and the
	// preview byte window (32 MiB) still pauses wide rows sooner.
	MaxPreviewRows = 10_000
)
