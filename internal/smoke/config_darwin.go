//go:build darwin

package smoke

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

// configResult captures a workbook's .bqlang/config.toml reaching bqpls through the
// query's real file URI.
type configResult struct {
	Formatted string // the query after Format, with the workbook's style
	// What the shared loader resolves for the lowercased path bqpls sees,
	// and the editor model's URI.
	Resolved, ResolvedStyle, ModelURI, DocPath string
	// Live Monaco options after [ui.editor] minimap = false, rulers = [72],
	// suggest_delay = 300, suggest_as_you_type = false.
	Options struct {
		Minimap       bool   `json:"minimap"`
		Rulers        []int  `json:"rulers"`
		SuggestDelay  int    `json:"suggestDelay"`
		SuggestInCode string `json:"suggestInCode"`
	}
	// The user file's max_bytes_billed must fail a run like BigQuery does.
	Limited    app.RunState
	LimitedErr string
	// A run refused because the folder's config is broken: the results
	// banner explains it, and no run starts.
	Refused refusedRun
	// Automatic labels of the jobs the fake recorded: the open query's
	// run, the Workbooks tree's Run of a query in another workbook, and a
	// run with [ui.labels] automatic = false.
	Open, Tree, Off jobLabels
	OpenWorkbook    string
	Err             string
}

// jobLabels are the labels a run's job was recorded with; Ran is false
// when no job was found.
type jobLabels struct {
	Ran    bool
	Labels map[string]string
}

// labelsSmokeWorkbook is the workbook the Workbooks tree's Run check
// creates; its label value is "labels_smoke-2".
const labelsSmokeWorkbook = "Labels Smoke.2"

// runLabels runs start and returns the labels its job was recorded with.
func runLabels(s *ui.Shell, start func()) jobLabels {
	run := waitRun(s, start)
	if run == nil || run.Snapshot().Job == nil {
		return jobLabels{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()

	job, err := s.JobsBackend().GetJob(ctx, *run.Snapshot().Job)
	if err != nil || job.Configuration == nil {
		return jobLabels{}
	}

	return jobLabels{Ran: true, Labels: job.Configuration.Labels}
}

// labelsFlow checks the automatic job labels while configFlow's user
// file (userText at user) is in place: the open query's workbook, the
// tree's Run of a query in another workbook, and none with the setting
// off. The fake records failed jobs too, so the file's byte limit does
// not matter.
func labelsFlow(s *ui.Shell, user, userText string, q store.Query, r *configResult) {
	r.OpenWorkbook = q.Workbook
	r.Open = runLabels(s, func() { s.RunSQL("SELECT order_id FROM orders LIMIT 5") })

	lib := s.Workspace.Library()

	wb, err := lib.CreateWorkbook(labelsSmokeWorkbook, time.Now())
	if err != nil {
		r.Err = err.Error()

		return
	}

	defer func() { _ = os.RemoveAll(wb.Path) }()

	other, err := lib.CreateQuery(wb.Name, "SELECT order_id FROM orders LIMIT 6")
	if err != nil {
		r.Err = err.Error()

		return
	}

	r.Tree = runLabels(s, func() { s.RunFileSQL("SELECT order_id FROM orders LIMIT 6", other.Path) })

	if err := os.WriteFile(user, []byte(userText+"\n[ui.labels]\nautomatic = false\n"), filePerm); err != nil {
		r.Err = err.Error()

		return
	}

	defer func() { _ = os.WriteFile(user, []byte(userText), filePerm) }()

	r.Off = runLabels(s, func() { s.RunSQL("SELECT order_id FROM orders LIMIT 7") })
}

type refusedRun struct {
	Started, Banner bool
	Title, Detail   string
	Bar             app.StatusMessage
}

const configSQL = "SELECT a FROM t WHERE b = 1"

// configFlow writes a .bqlang/config.toml that lowercases keywords next to
// the open query and formats it through bqpls. Only a document under its real path
// can find that file; the old fixed editor URI kept the default upper case.
func configFlow(s *ui.Shell, dir string) configResult {
	var r configResult

	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open library query"

		return r
	}

	cfg := bqconfig.FolderConfigPath(filepath.Dir(q.Path))
	if err := os.MkdirAll(filepath.Dir(cfg), 0o750); err != nil {
		r.Err = err.Error()

		return r
	}

	defer func() { _ = os.RemoveAll(filepath.Dir(cfg)) }()

	if err := os.WriteFile(cfg, []byte("[format]\nkeyword_style = \"LOWER_CASE\"\n"), filePerm); err != nil {
		r.Err = err.Error()

		return r
	}

	// bqpls keeps a document's configuration until told it changed; the
	// app tells it when it comes to the front (bqpls/reloadConfig).
	onMain(s.ApplyUserSettings)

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
	onMain(func() { r.Formatted = s.Workspace.Tab().SQL; r.DocPath = s.Workspace.DocPath() })

	if cfg, err := s.Config().ConfigFor(strings.ToLower(r.DocPath), false); err != nil {
		r.Resolved = "error: " + err.Error()
	} else {
		r.Resolved, r.ResolvedStyle = cfg.ConfigPath, string(cfg.PrintOptions.KeywordStyle)
	}

	// The fake bills 10 MiB: a 1 MB limit in the user file must fail the run.
	user := filepath.Join(dir, "state", bqconfig.FileName)
	if err := os.WriteFile(user, []byte("[cost]\nmax_bytes_billed = \"1 MB\"\n"), filePerm); err != nil {
		r.Err = err.Error()

		return r
	}

	defer func() { _ = os.Remove(user) }()

	// [ui.editor] reaches Monaco through ApplyUserSettings.
	editorUser := "[cost]\nmax_bytes_billed = \"1 MB\"\n\n[ui.editor]\nminimap = false\nrulers = [72]\n" +
		"suggest_delay = 300\nsuggest_as_you_type = false\n"
	if err := os.WriteFile(user, []byte(editorUser), filePerm); err != nil {
		r.Err = err.Error()

		return r
	}

	onMain(s.ApplyUserSettings)

	if raw, err := s.Editor.ProbeOptions(loadTimeout); err == nil {
		_ = json.Unmarshal(raw, &r.Options)

		var probe struct {
			URI string `json:"uri"`
		}

		_ = json.Unmarshal(raw, &probe)
		r.ModelURI = probe.URI
	} else {
		r.Err = err.Error()
	}

	if run := waitRun(s, func() { s.RunSQL("SELECT order_id FROM orders LIMIT 5") }); run != nil {
		snap := run.Snapshot()
		r.Limited = snap.State

		if snap.Err != nil {
			r.LimitedErr = snap.Err.Error()
		}
	}

	labelsFlow(s, user, editorUser, q, &r)

	if err := os.WriteFile(cfg, []byte("[format\n"), filePerm); err != nil {
		r.Err = err.Error()

		return r
	}

	onMain(func() {
		before := s.Results.Current()
		s.RunSQL("SELECT order_id FROM orders LIMIT 5")
		r.Refused.Started = s.Results.Current() != before
		r.Refused.Banner = s.Results.Banner.Visible()
		r.Refused.Title, r.Refused.Detail, _ = s.Results.Banner.Text()
		r.Refused.Bar = s.Message()
	})

	return r
}

func configChecks(rep *Report, r configResult) {
	rep.check("config-folder-format", r.Err == "" && strings.HasPrefix(strings.TrimSpace(r.Formatted), "select"),
		"formatted %q; loader resolved %q (%s) for doc %q; model %q %s",
		r.Formatted, r.Resolved, r.ResolvedStyle, r.DocPath, r.ModelURI, r.Err)
	rep.check("config-editor-options", !r.Options.Minimap && len(r.Options.Rulers) == 1 && r.Options.Rulers[0] == 72,
		"minimap %v, rulers %v", r.Options.Minimap, r.Options.Rulers)
	rep.check("config-editor-autocomplete", r.Options.SuggestDelay == 300 && r.Options.SuggestInCode == "off",
		"suggest delay %d ms, suggestions in code %q", r.Options.SuggestDelay, r.Options.SuggestInCode)
	rep.check("config-bytes-limit", r.Limited == app.RunFailed && strings.Contains(r.LimitedErr, "bytes billed"),
		"run %v: %s", r.Limited, r.LimitedErr)

	open, tree, off := r.Open.Labels, r.Tree.Labels, r.Off.Labels
	rep.check("config-job-labels",
		r.Open.Ran && open[app.LabelRunBy] == app.RunByBqui && open[app.LabelWorkbook] == app.WorkbookLabel(r.OpenWorkbook) &&
			r.Tree.Ran && tree[app.LabelRunBy] == app.RunByBqui && tree[app.LabelWorkbook] == "labels_smoke-2" &&
			r.Off.Ran && off[app.LabelRunBy] == "" && off[app.LabelWorkbook] == "",
		"open query (workbook %q): ran %v %v; tree Run: ran %v %v; automatic = false: ran %v %v",
		r.OpenWorkbook, r.Open.Ran, open, r.Tree.Ran, tree, r.Off.Ran, off)

	f := r.Refused
	rep.check("config-error-banner", !f.Started && f.Banner && f.Title == "Could not apply the bqlang settings" &&
		strings.Contains(f.Detail, "toml") && f.Bar.Level == app.StatusWarning, // the banner is orange too
		"run started %v; banner %v %q %q; bar %+v", f.Started, f.Banner, f.Title, f.Detail, f.Bar)
}
