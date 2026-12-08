package smoke

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/ui"
)

const lspProbeTimeout = 30 * time.Second

// lspFixSQL has one CV04 finding, from a default lint rule whose fix is
// safe (so Fix All applies it) and needs no table schemas:
// COUNT(1) → COUNT(*).
const (
	lspFixSQL  = "SELECT COUNT(1) AS n FROM UNNEST([1]) AS x;\n"
	lspFixCode = "CV04"
	lspFixed   = "COUNT(*)"
)

// lspResult is what the page's lspProbe saw Monaco's LSP client do.
type lspResult struct {
	Completion struct {
		Labels []string `json:"labels"`
		Line   string   `json:"line"`
	} `json:"completion"`
	QuickFix struct {
		Markers []string `json:"markers"`
		Items   []string `json:"items"`
	} `json:"quickFix"`
	FixAll struct {
		Before           string `json:"before"`
		After            string `json:"after"`
		BuiltinSupported bool   `json:"builtinSupported"`
	} `json:"fixAll"`
	err error
}

// lspFlow runs the probe. Call from a worker goroutine.
func lspFlow(s *ui.Shell) lspResult {
	var r lspResult

	raw, err := s.Editor.ProbeLSP(lspFixSQL, lspFixCode, lspProbeTimeout)
	if err == nil {
		err = json.Unmarshal(raw, &r)
		if !editorFlushed(s.Editor, loadTimeout) && err == nil {
			err = errors.New("editor flush timed out")
		}
	}

	r.err = err

	return r
}

// selectWord matches a line that is exactly the keyword SELECT, with any
// trailing space a completion may add, so SELSELECT fails.
var selectWord = regexp.MustCompile(`^SELECT\s*$`)

func lspChecks(rep *Report, r lspResult) {
	rep.check("editor-lsp-probe", r.err == nil, "probe: %v", errText(r.err))

	if r.err != nil {
		return
	}

	rep.check("editor-completion-replaces-prefix", selectWord.MatchString(r.Completion.Line),
		"after SEL + accept: %q (top items: %s)", r.Completion.Line, strings.Join(r.Completion.Labels, " | "))

	fixes := 0

	for _, it := range r.QuickFix.Items {
		if strings.HasPrefix(it, lspFixCode+":") {
			fixes++
		}
	}

	rep.check("editor-quick-fix", fixes > 0, "markers %v; quick fix menu: %s",
		r.QuickFix.Markers, strings.Join(r.QuickFix.Items, " | "))
	rep.check("editor-fix-all", strings.Contains(r.FixAll.Before, "COUNT(1)") && strings.Contains(r.FixAll.After, lspFixed),
		"before %q, after %q (Monaco's own Fix All enabled: %v)", strings.TrimSpace(r.FixAll.Before), strings.TrimSpace(r.FixAll.After), r.FixAll.BuiltinSupported)
}
