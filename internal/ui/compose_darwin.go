package ui

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/formatter"
	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/objc"
)

// composeHost gives the Compose controller the editor's page, bqpls and
// the query's configuration. Every method is safe off the main thread.
type composeHost struct {
	p   *EditorPane
	cfg *bqconfig.Loader
}

func (h composeHost) Send(m compose.Message) { _ = h.p.Bridge.SendApp("compose", m) }

// Window hands a message to the Compose window on the main thread.
func (h composeHost) Window(m compose.Message) {
	if h.p.opts.OnComposeWindow != nil {
		h.p.opts.Post(func() { h.p.opts.OnComposeWindow(m) })
	}
}

func (h composeHost) ModelChosen(agent string, p compose.Pick) {
	if h.p.opts.OnComposeModel != nil {
		h.p.opts.OnComposeModel(agent, p)
	}
}

func (h composeHost) Statements(ctx context.Context, uri string) ([]lsp.StatementInfo, error) {
	return h.p.Bridge.Statements(ctx, uri)
}

// DocumentTables asks bqpls for the tables. A bqpls without the request
// answers "method not found", and the prompt goes without its block.
func (h composeHost) DocumentTables(ctx context.Context, uri string, refs []string) (lsp.DocumentTablesResult, error) {
	var res lsp.DocumentTablesResult

	err := h.p.Bridge.Call(ctx, "bqpls/documentTables", lsp.DocumentTablesParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: strings.ToLower(uri)}, ExtraRefs: refs,
	}, &res)

	return res, err
}

// PrintOptions are the formatter options of the query's
// .bqlang/config.toml, found from the model's file URI.
func (h composeHost) PrintOptions(uri string) *formatter.PrintOptions {
	if h.cfg == nil {
		return nil
	}

	path := ""
	if u, err := url.Parse(uri); err == nil && u.Scheme == "file" {
		path = u.Path
	}

	cfg, err := h.cfg.ConfigFor(path, path == "")
	if err != nil || cfg == nil {
		return nil
	}

	return cfg.PrintOptions
}

// composeDir is bqui's folder for the agent CLIs.
func composeDir(override string) string {
	if override != "" {
		return override
	}

	if dir, err := os.UserCacheDir(); err == nil {
		return filepath.Join(dir, "bqui", "compose")
	}

	return filepath.Join(os.TempDir(), "bqui-compose")
}

// newAppCompose starts the Compose service every window's boxes share,
// so the agent CLIs, their warm sessions and keep_warm are counted once
// for the app. Nothing runs until the user opens a box.
func (a *App) newAppCompose() {
	a.compose = compose.NewService(compose.ServiceOptions{Dir: composeDir(a.opts.ComposeDir), Logger: slog.Default()})
	// Each window's status bar segment follows boxes opening and
	// settings changes.
	a.compose.SetOnChange(func() {
		objc.Main(func() { // app-wide: every window's segment and Settings
			for _, s := range a.windows {
				s.refreshComposeSegment()
			}

			a.refreshAgentsStatus()
		})
	})
}

// newCompose gives the window's editor its Compose controller.
func (s *Shell) newCompose(cfg *bqconfig.Loader) {
	s.Editor.compose = compose.NewController(s.compose, composeHost{p: s.Editor, cfg: cfg}, slog.Default())

	if s.Bar != nil {
		s.newComposeSegment()
	}
}

// closeCompose ends the window's boxes when the window closes; the
// agents stay with the app for other windows.
func (s *Shell) closeCompose() {
	if s.Editor != nil && s.Editor.compose != nil {
		s.Editor.compose.Close()
	}
}

// applyComposeSettings applies [ui.compose] and the rules file; it runs
// with the other [ui] settings. It returns the configuration warnings.
func (s *Shell) applyComposeSettings(ui map[string]any) []string {
	set, warnings := compose.ParseSettings(ui)

	rules, err := compose.LoadRules(set.Rules)
	if err != nil {
		warnings = append(warnings, err.Error())
	}

	old := s.compose.Settings()
	s.compose.Configure(set, rules)

	// The service is shared: only the first window to apply sees the
	// change, so every window closes its own boxes while Compose is off.
	if set.Agent == compose.AgentOff {
		s.Editor.compose.Disable(composeOffText)
	}

	// The Compose Agent menu lists the configured agents.
	if !slices.Equal(compose.AgentChoices(set), compose.AgentChoices(old)) {
		s.RebuildMenus()
	}

	return warnings
}

// Compose opens the Compose box at the cursor (Query ▸ Compose…).
func (s *Shell) Compose() { s.Editor.Action("bqui.compose") }

// composeTable is a table handed to the Compose box from a table's menu:
// Ref is the name bqpls looks up, Label the name the box shows.
type composeTable struct {
	Ref   string `json:"ref"`
	Label string `json:"label"`
}

// pickedTable is info as a Compose box carries it. A shard group is
// looked up by its newest shard, as Preview reads it, and shown with its
// wildcard.
func pickedTable(info app.ObjectInfo) composeTable {
	r := info.ObjectRef()

	return composeTable{Ref: r.Project + "." + r.Dataset + "." + r.Table, Label: strings.Trim(info.SQLName(), "`")}
}

// ComposeWithTable opens the Compose box with info's metadata and schema
// in the prompt (Compose in Current Query… and Compose in New Query… on a
// table's menu). In the current query the box opens at the cursor, or
// takes the table when a box there waits for an instruction; otherwise a
// new query opens first, in the selected workbook.
func (s *Shell) ComposeWithTable(info app.ObjectInfo, newQuery bool) {
	if newQuery && !s.createQuery(s.Workbooks.SelectedWorkbook(), "", "", "Compose in New Query") {
		return
	}

	s.Editor.ComposeTables([]composeTable{pickedTable(info)})
}

// composeInCurrentEnabled offers Compose in Current Query… while Compose
// is on and the editor holds an editable query.
func (s *Shell) composeInCurrentEnabled() bool { return s.composeEnabled() && !s.readOnly }

// ComposeTables focuses the editor and opens the Compose box with tables
// picked for the prompt. It goes through the app queue, so it follows the
// text of a query opened just before.
func (p *EditorPane) ComposeTables(tables []composeTable) {
	p.Focus()
	_ = p.Bridge.SendApp("composeTables", map[string]any{"tables": tables})
}

// composeEnabled keeps Compose… available unless agent = "off": a missing
// CLI is explained inside the box, which a disabled item cannot do.
func (s *Shell) composeEnabled() bool {
	return s.compose == nil || s.compose.Settings().Agent != compose.AgentOff
}

// StopCompose ends every window's boxes and stops the agent CLIs, at
// quit.
func (a *App) StopCompose() {
	for _, s := range a.windows {
		s.closeCompose()
	}

	if a.compose != nil {
		a.compose.Stop()
	}
}

// ComposeService is the shell's Compose service (smoke checks).
func (s *Shell) ComposeService() *compose.Service { return s.compose }

// onCompose hands a page message to the controller, a hidden box's news
// to the shell, or a probe report to the smoke check waiting for it.
func (p *EditorPane) onCompose(method string, params json.RawMessage) {
	var m struct {
		Op   string `json:"op"`
		Doc  string `json:"doc"`
		Kind string `json:"kind"`
		Text string `json:"text"`
	}

	_ = json.Unmarshal(params, &m)

	switch method {
	case "composeProbe":
		select {
		case p.composeProbe <- params:
		default:
		}

		return
	case "composeStatus":
		if p.opts.OnComposeStatus != nil {
			p.opts.OnComposeStatus(m.Doc, m.Kind, m.Text)
		}

		return
	}

	if m.Op == "open" && p.opts.OnComposeOpen != nil {
		p.opts.OnComposeOpen(m.Doc)
	}

	if p.compose != nil {
		p.compose.Handle(params)
	}
}

// maxComposeDocs bounds the queries remembered for status bar messages.
const maxComposeDocs = 16

// composeDoc is a query a Compose box opened on.
type composeDoc struct{ key, path, name string }

// onComposeOpen remembers the shown query's path and name under its key,
// for a later "Compose ready in …" message.
func (s *Shell) onComposeOpen(doc string) {
	d := composeDoc{key: doc}
	if s.Workspace.Tab().File != "" {
		d.path = s.Workspace.DocPath()
	}

	_, d.name = s.Workspace.Heading()

	s.composeDocs = slices.DeleteFunc(s.composeDocs, func(x composeDoc) bool { return x.key == doc })
	s.composeDocs = append(s.composeDocs, d)

	if n := len(s.composeDocs); n > maxComposeDocs {
		s.composeDocs = slices.Delete(s.composeDocs, 0, n-maxComposeDocs)
	}
}

// onComposeStatus tells the user about a box whose query is not shown;
// clicking the message opens that query, where the box shows the answer
// or the failure.
func (s *Shell) onComposeStatus(doc, kind, text string) {
	d := composeDoc{name: "another query"}

	if i := slices.IndexFunc(s.composeDocs, func(x composeDoc) bool { return x.key == doc }); i >= 0 {
		d = s.composeDocs[i]
	}

	var open func()
	if d.path != "" {
		path := d.path
		open = func() { s.OpenQuery(path) }
	}

	m := app.NewStatus(app.StatusInfo, "Compose ready in "+d.name)
	if kind == "failed" {
		m = app.NewStatus(app.StatusWarning, "Compose failed in "+d.name+": "+text)
	}

	if s.Bar == nil {
		return
	}

	if s.Results != nil {
		s.Results.ClearProblem()
	}

	s.Bar.PostAction(m, open)
}

// DidBecomeActive runs each time bqui comes to the front. Settings edited
// elsewhere apply to every window; a Compose box whose CLI was not logged
// in or not found tries again (with backoff); each window's library is
// read again for ⌘1–⌘9 and a shown Workbooks tree (libraryActivated).
func (a *App) DidBecomeActive() {
	a.ApplyUserSettings()

	for _, s := range a.windows {
		s.libraryActivated()

		if s.Editor != nil && s.Editor.compose != nil {
			s.Editor.compose.RetryOnReturn()
		}
	}
}

// ClickStatus clicks the status bar message (smoke checks).
func (s *Shell) ClickStatus() { s.Bar.Click() }

// ProbeCompose drives the Compose box with one action ("open", "send",
// "type", "accept", "discard", "refine", "escape", "stop", "close",
// "runKey", "model", "scrollEnd" or "" to only read it) and returns what
// the page reports (smoke checks). "escape" with text "button" presses Esc
// on the box's first button instead of its field. Call from a worker
// goroutine.
func (p *EditorPane) ProbeCompose(do, text string, timeout time.Duration) (json.RawMessage, error) {
	p.opts.Post(func() {
		_ = p.Bridge.SendApp("composeProbe", map[string]string{"do": do, "text": text})
	})

	select {
	case r := <-p.composeProbe:
		return r, nil
	case <-time.After(timeout):
		return nil, errors.New("compose probe timed out")
	}
}
