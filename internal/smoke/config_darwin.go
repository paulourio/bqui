//go:build darwin

package smoke

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/ui"
)

// configResult captures a workbook's bqlang.toml reaching bqpls through the
// query's real file URI.
type configResult struct {
	Formatted string // the query after Format, with the workbook's style
	Err       string
}

const configSQL = "SELECT a FROM t WHERE b = 1"

// configFlow writes a bqlang.toml that lowercases keywords next to the open
// query and formats it through bqpls. Only a document under its real path
// can find that file; the old fixed editor URI kept the default upper case.
// The open query was renamed and moved by renameFlow, so its model must have
// followed it.
func configFlow(s *ui.Shell, _ string) configResult {
	var r configResult

	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open library query"

		return r
	}

	cfg := filepath.Join(filepath.Dir(q.Path), bqconfig.FileName)
	if err := os.WriteFile(cfg, []byte("[format]\nkeyword_style = \"LOWER_CASE\"\n"), filePerm); err != nil {
		r.Err = err.Error()

		return r
	}

	defer func() { _ = os.Remove(cfg) }()

	sqlIs := func(want string) func() bool {
		return func() bool { return s.Workspace.Tab().SQL == want }
	}

	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(configSQL) })

	if !waitMain(loadTimeout, sqlIs(configSQL)) {
		r.Err = "typed SQL never reached the workspace"

		return r
	}

	onMain(s.Editor.Format)
	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL != configSQL })
	onMain(func() { r.Formatted = s.Workspace.Tab().SQL })

	return r
}

func configChecks(rep *Report, r configResult) {
	rep.check("config-folder-format", r.Err == "" && strings.HasPrefix(strings.TrimSpace(r.Formatted), "select"),
		"formatted %q %s", r.Formatted, r.Err)
}
