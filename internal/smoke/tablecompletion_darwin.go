//go:build darwin

package smoke

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/ui"
)

// tableCompletionSteps are typed after "SELECT word FROM", key by key: a space
// must open the list, a backtick too, and narrowing past the first answer's
// 50 tables must ask bqls again (isIncomplete) to reach table_199x.
var tableCompletionSteps = []string{" ", "`", app.FakeProject + "." + app.FakeScaleDataset + ".", "t", "able_199"}

type tableCompletionStep struct {
	Typed  string   `json:"typed"`
	Labels []string `json:"labels"`
}

type tableCompletionResult struct {
	Steps []tableCompletionStep `json:"steps"`
	Err   string                `json:"-"`
}

// tableCompletionFlow types table references in the editor as the user
// does and records the suggestions after each key group. It runs after the
// explorer flow, whose listings seed the catalog bqls completes from.
func tableCompletionFlow(s *ui.Shell) tableCompletionResult {
	var r tableCompletionResult

	raw, err := s.Editor.ProbeTableCompletion("SELECT word FROM", tableCompletionSteps, time.Minute)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	if err := json.Unmarshal(raw, &r); err != nil {
		r.Err = err.Error()
	}

	return r
}

func tableCompletionChecks(rep *Report, r tableCompletionResult) {
	step := func(i int) tableCompletionStep {
		if i < len(r.Steps) {
			return r.Steps[i]
		}

		return tableCompletionStep{}
	}

	rep.check("table-completion-space", r.Err == "" && len(step(0).Labels) > 0,
		"after \"FROM \": %q %s", step(0).Labels, r.Err)
	rep.check("table-completion-backtick", len(step(1).Labels) > 0, "after \"FROM `\": %q", step(1).Labels)

	last := step(len(tableCompletionSteps) - 1)
	refined := false

	for _, l := range last.Labels {
		if strings.Contains(l, "table_199") {
			refined = true
		}
	}

	rep.check("table-completion-refines", refined,
		"after typing past the first 50 tables: %q (first list %q)", last.Labels, step(3).Labels)
}
