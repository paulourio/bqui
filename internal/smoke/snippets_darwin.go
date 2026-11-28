package smoke

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/ui"
)

// smokeSnippet is a VS Code snippet file with comments and a trailing
// comma, as users write them.
const smokeSnippet = `{
	// bqui smoke
	"Smoke daily": {
		"prefix": "bqsmokedaily",
		"body": ["SELECT name", "FROM ${1:my_table}", "WHERE day = ${2:CURRENT_DATE()}"],
	},
}`

type snippetResult struct {
	Labels []string `json:"labels"`
	Value  string   `json:"value"`
	Err    string   `json:"-"`
}

// snippetsFlow writes a snippet file into the open query's
// .bqlang/snippets folder, reloads the way activation does, accepts the
// snippet in the editor and removes the folder again.
func snippetsFlow(s *ui.Shell) snippetResult {
	var r snippetResult

	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open library query"

		return r
	}

	dir := filepath.Join(filepath.Dir(q.Path), bqconfig.DirName, app.SnippetsDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		r.Err = err.Error()

		return r
	}

	defer func() { _ = os.RemoveAll(filepath.Dir(dir)) }()

	if err := os.WriteFile(filepath.Join(dir, "smoke.code-snippets"), []byte(smokeSnippet), filePerm); err != nil {
		r.Err = err.Error()

		return r
	}

	var before uint64

	onMain(func() { before, _ = s.Snippets(); s.ApplyUserSettings() })

	if !waitMain(loadTimeout, func() bool { n, _ := s.Snippets(); return n > before }) {
		r.Err = "snippets were never reloaded"

		return r
	}

	raw, err := s.Editor.ProbeCompletion("bqsmokedai", selfTestTimeout)
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}

	if err != nil {
		r.Err = err.Error()
	}

	return r
}

func snippetsChecks(rep *Report, r snippetResult) {
	want := "SELECT name\nFROM my_table\nWHERE day = CURRENT_DATE()"
	rep.check("editor-user-snippet", r.Err == "" && r.Value == want,
		"after bqsmokedai + accept: %q (offered: %s) %s", r.Value, strings.Join(r.Labels, " | "), r.Err)
}
