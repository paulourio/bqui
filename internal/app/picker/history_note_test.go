package picker

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// TestJobHistoryNoteInTelescopeAndHistory: both job lists say BigQuery
// keeps about 180 days of job history for a window reaching further back,
// and neither does at 180 days; Telescope only while jobs are checked.
func TestJobHistoryNoteInTelescopeAndHistory(t *testing.T) {
	const note = "BigQuery keeps about 180 days of job history"

	updates := make(chan Update, 64)
	session := New(Options{}, func(u Update) { updates <- u })
	t.Cleanup(session.Close)

	for _, c := range []struct {
		prompt  string
		sources Source
		want    bool
	}{
		{"past:181d", Jobs, true},
		{"past:180d", Jobs, false},
		{"past:181d", Queries, false},
	} {
		u := runPickerSearch(t, session, updates, Request{Mode: All, Sources: c.sources, Prompt: c.prompt})
		if strings.Contains(u.Note, note) != c.want {
			t.Errorf("Telescope %q (sources %b): note %q, want the job history note %v", c.prompt, c.sources, u.Note, c.want)
		}

		if c.sources != Jobs {
			continue
		}

		if got := app.ParseJobQuery(c.prompt).Note(); strings.Contains(got, note) != c.want {
			t.Errorf("History %q: note %q, want the job history note %v", c.prompt, got, c.want)
		}
	}
}
