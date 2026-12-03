//go:build darwin

package smoke

import (
	"time"

	"github.com/paulourio/bqui/internal/ui"
)

// sampleResult captures the sample notes of Copy All on a paged result:
// with rows left on the server, then with every row loaded.
type sampleResult struct {
	Started                 bool
	ResultsNote, JSONNote   string // after Copy All of the first window
	ResultsAfter, JSONAfter string // after Copy All of every row
	LoadedFirst, LoadedAll  int64
	Restored                bool // the 5,000-row result is shown again
}

// sampleFlow runs the 200,000-row REST query (a first window of 10,000
// rows), copies all of it from the results grid and the JSON tab, loads
// every window and copies again. It shows the 5,000-row result again at
// the end, for the phases that follow.
func sampleFlow(s *ui.Shell) sampleResult {
	var r sampleResult

	run := waitRun(s, func() { s.SelectTab(ui.TabResults); s.RunSQL(restSQL) })
	if r.Started = run != nil; !r.Started {
		return r
	}

	waitMain(loadTimeout, func() bool { _, more := s.Results.LoadedRows(); return more && !run.Snapshot().LoadingMore })
	onMain(func() { r.LoadedFirst, _ = s.Results.LoadedRows() })

	copyAll := func() (results, json string) {
		jsonPaste(s, func() { s.Results.RunMenuItem("Copy ▸ All as NDJSON", 0, "") })
		jsonPaste(s, func() { s.JSON.RunMenuItem("Copy All as NDJSON", -1) })
		onMain(func() { results, json = s.Results.SampleNote(), s.JSON.SampleNote() })

		return results, json
	}

	r.ResultsNote, r.JSONNote = copyAll()

	// Load every window, as the profile's query phase does.
	for range 200 {
		var more bool

		onMain(func() {
			_, more = s.Results.LoadedRows()
			run.FetchMore(1_000_000)
		})

		if !more {
			break
		}

		time.Sleep(50 * time.Millisecond)
	}

	waitMain(loadTimeout, func() bool { _, more := s.Results.LoadedRows(); return !more })
	onMain(func() { r.LoadedAll, _ = s.Results.LoadedRows() })

	r.ResultsAfter, r.JSONAfter = copyAll()

	r.Restored = waitRun(s, func() { s.RunSQL(replacedSQL) }) != nil

	return r
}

func sampleChecks(rep *Report, r sampleResult) {
	want := "Sample: Copy All copied the first 10,000 of 200,000 rows."
	rep.check("results-sample-note", r.Started && r.LoadedFirst == 10_000 && r.ResultsNote == want &&
		r.LoadedAll == restRows && r.ResultsAfter == "" && r.Restored,
		"first %d rows: %q; all %d rows: %q (want %q, then none)", r.LoadedFirst, r.ResultsNote, r.LoadedAll, r.ResultsAfter, want)
	rep.check("json-sample-note", r.Started && r.JSONNote == want && r.JSONAfter == "",
		"first window: %q; all rows: %q", r.JSONNote, r.JSONAfter)
}
