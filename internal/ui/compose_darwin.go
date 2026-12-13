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
	"sync"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/formatter"
	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// composeHost gives the Compose controller the editor's page, bqpls and
// the query's configuration. Every method is safe off the main thread.
type composeHost struct {
	p            *EditorPane
	cfg          *bqconfig.Loader
	ws           func() *app.Workspace
	idx          *composeDocIndex
	stores       *editor.SharedStores
	loadedTables func() []app.ObjectInfo
	queries      app.QueryBackend
	fake         bool
}

// composeDocIndex maps snapshot file paths to stable document keys so
// PrintOptions resolves renamed/moved queries dynamically off the main thread.
type composeDocIndex struct {
	mu     sync.RWMutex
	byPath map[string]string
}

func (idx *composeDocIndex) record(path, doc string) {
	if idx == nil || path == "" || doc == "" {
		return
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	if idx.byPath == nil {
		idx.byPath = map[string]string{}
	}

	if len(idx.byPath) >= maxComposeDocs*2 {
		clear(idx.byPath)
	}

	idx.byPath[filepath.Clean(path)] = doc
}

func (idx *composeDocIndex) docFor(path string) string {
	if idx == nil || path == "" {
		return ""
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return idx.byPath[filepath.Clean(path)]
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
// .bqlang/config.toml, resolving the query's current path dynamically when a
// query or workbook has been renamed or moved since the Compose box opened.
func (h composeHost) PrintOptions(uri string) *formatter.PrintOptions {
	if h.cfg == nil {
		return nil
	}

	path := ""
	if u, err := url.Parse(uri); err == nil && u.Scheme == "file" {
		path = u.Path
	}

	if h.ws != nil {
		if doc := h.idx.docFor(path); doc != "" {
			if live, ok := resolveLibraryDoc(h.ws(), doc); ok && live != "" {
				path = live
			}
		}
	}

	cfg, err := h.cfg.ConfigFor(path, path == "")
	if err != nil || cfg == nil {
		return nil
	}

	return cfg.PrintOptions
}

// SearchTables implements Compose's search_tables agent tool over bqpls's
// local catalog cache and already-loaded Explorer datasets without remote
// listing calls.
func (h composeHost) SearchTables(ctx context.Context, words string) []compose.TableSearchHit {
	var loaded []app.ObjectInfo
	if h.loadedTables != nil {
		loaded = h.loadedTables()
	}

	// Fake/smoke sessions must not search the shared bqlang cache.db, which
	// can hold real user tables and crowd out fake Explorer tables.
	if h.fake {
		return app.SearchComposeTables(ctx, nil, loaded, words)
	}

	st := h.p.Bridge.SharedStore()
	if st == nil && h.stores != nil {
		var release func()

		st, release = h.stores.AcquireCurrent() // held for the call
		defer release()
	}

	return app.SearchComposeTables(ctx, st, loaded, words)
}

func (h composeHost) dryRunTarget(uri string) (project, dataset string, apiEnabled bool) {
	o := h.p.Configured()
	merged := &o

	if h.cfg != nil {
		path := ""
		if u, err := url.Parse(uri); err == nil && u.Scheme == "file" {
			path = u.Path
		}

		if h.ws != nil {
			if doc := h.idx.docFor(path); doc != "" {
				if live, ok := resolveLibraryDoc(h.ws(), doc); ok && live != "" {
					path = live
				}
			}
		}

		if cfg, err := h.cfg.ConfigFor(path, path == ""); err == nil && cfg != nil && cfg.LSP != nil {
			merged = bqconfig.MergeLSPOptionsOver(&o, cfg.LSP, cfg.LSPDefined, nil, bqconfig.LSPDefinedFields{})
		}
	}

	project, dataset, apiEnabled = merged.DefaultProject, merged.DefaultDataset, merged.BigQueryAPIEnabled
	if h.p.composeDryRunForTest() {
		apiEnabled = true
	}

	return project, dataset, apiEnabled
}

// DryRunEnabled reports whether BigQuery dry-run validation is active.
func (h composeHost) DryRunEnabled(uri string) bool {
	if h.queries == nil {
		return false
	}

	_, _, enabled := h.dryRunTarget(uri)

	return enabled
}

// HasDryRunOK checks whether bqpls already holds a recent successful dry-run
// estimate for sql.
func (h composeHost) HasDryRunOK(uri, sql string) bool {
	st := h.p.Bridge.SharedStore()
	if st == nil && h.stores != nil {
		var release func()

		st, release = h.stores.AcquireCurrent() // held for the call
		defer release()
	}

	if st == nil {
		return false
	}

	project, dataset, _ := h.dryRunTarget(uri)
	_, ok := st.GetDryRun(project, dataset, sql)

	return ok
}

// DryRun executes a BigQuery dry run of sql and returns BigQuery's rejection
// message when BigQuery rejects the query, or ("", err) on transport errors.
func (h composeHost) DryRun(ctx context.Context, uri, sql string) (string, error) {
	if h.queries == nil {
		return "", nil
	}

	project, dataset, _ := h.dryRunTarget(uri)
	req := bq.QueryRequest{SQL: sql, Project: project, DryRun: true}
	if dataset != "" {
		if ds, err := bq.ParseDatasetRef(dataset, project); err == nil {
			req.DefaultDataset = &ds
		}
	}

	_, err := h.queries.Query(ctx, req)
	if err == nil {
		return "", nil
	}

	if qe, ok := errors.AsType[*bq.QueryError](err); ok {
		return qe.Message, nil
	}

	return "", err
}

// resolveLibraryDoc resolves a query's stable file ID dynamically through ws's
// sidecars and Library to its path (off the main thread only).
func resolveLibraryDoc(ws *app.Workspace, doc string) (path string, ok bool) {
	lib := docLibrary(ws, doc)
	if lib == nil {
		return "", false
	}

	if p, _, found := statLibraryDoc(lib, ws.Sidecars().PathOf(doc)); found {
		return p, true
	}

	p, _, found := lookupLibraryDoc(ws, lib, doc)

	return p, found
}

// docLibrary is ws's library when doc can name one of its queries, else
// nil: untitled and job documents never do.
func docLibrary(ws *app.Workspace, doc string) *store.Library {
	if ws == nil || doc == "" || strings.HasPrefix(doc, "untitled:") || strings.HasPrefix(doc, "job:") {
		return nil
	}

	return ws.Library()
}

// quickLibraryDoc is resolveLibraryDoc's main-thread part: the sidecar
// binding and one stat. A miss needs lookupLibraryDoc, off the main
// thread.
func quickLibraryDoc(ws *app.Workspace, doc string) (path, name string, ok bool) {
	lib := docLibrary(ws, doc)
	if lib == nil {
		return "", "", false
	}

	return statLibraryDoc(lib, ws.Sidecars().PathOf(doc))
}

// lookupLibraryDoc finds doc through the state database (up to 500 ms)
// and then a walk of the library (up to maxTreeEntries queries, reading
// each one's head). Never on the main thread.
func lookupLibraryDoc(ws *app.Workspace, lib *store.Library, doc string) (path, name string, ok bool) {
	if db := ws.DB(); db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		dbPath, err := db.PathByFileIdentity(ctx, doc)
		cancel()

		if err == nil {
			if p, n, found := statLibraryDoc(lib, dbPath); found {
				ws.Sidecars().Bind(doc, p)

				return p, n, true
			}
		}
	}

	if p, n, found := scanLibraryDoc(lib, doc); found {
		ws.Sidecars().Bind(doc, p)

		return p, n, true
	}

	return "", "", false
}

func statLibraryDoc(lib *store.Library, p string) (path, name string, ok bool) {
	if p == "" {
		return "", "", false
	}

	if _, err := os.Stat(p); err != nil {
		return "", "", false
	}

	if q, found := lib.Find(p); found {
		return q.Path, q.DisplayTitle(), true
	}

	return p, strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)), true
}

func scanLibraryDoc(lib *store.Library, doc string) (path, name string, ok bool) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	checked := 0
	_, _ = lib.WalkPickerQueries(ctx, func(q store.Query) {
		checked++
		if checked > maxTreeEntries {
			cancel()

			return
		}

		if id, err := store.QueryID(q.Path); err == nil && id == doc {
			path, name, ok = q.Path, q.DisplayTitle(), true
			cancel()
		}
	})

	return path, name, ok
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
	opts := compose.ServiceOptions{Dir: composeDir(a.opts.ComposeDir), Logger: slog.Default()}
	if a.opts.ChildPath != nil {
		opts.Finder = composeFinderWithPath(a.opts.ChildPath)
	}

	a.compose = compose.NewService(opts)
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
	s.composeIdx = &composeDocIndex{}

	host := composeHost{
		p: s.Editor, cfg: cfg, ws: s.workspace, idx: s.composeIdx,
		stores: s.stores, queries: s.opts.Queries, fake: !s.opts.Live,
		loadedTables: func() []app.ObjectInfo {
			if s.Explorer == nil {
				return nil
			}

			return s.Explorer.Model.LoadedTables()
		},
	}
	s.Editor.compose = compose.NewController(s.compose, host, slog.Default())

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
	if s.opts.ChildPath != nil {
		set.Path = appendChildPathDirs(set.Path, s.opts.ChildPath())
	}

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

	return composeTable{Ref: r.Project + "." + r.Dataset + "." + r.Table, Label: info.SQLPath()}
}

// ComposeWithTable opens the Compose box with info's metadata and schema
// in the prompt (Compose in Current Query… and Compose in New Query… on a
// table's menu). In the current query the box opens at the cursor, or
// takes the table when a box there waits for an instruction; otherwise a
// new query opens first, in the selected workbook.
func (s *Shell) ComposeWithTable(info app.ObjectInfo, newQuery bool) {
	compose := func() { s.Editor.ComposeTables([]composeTable{pickedTable(info)}) }

	if newQuery {
		s.createQuery(s.Workbooks.SelectedWorkbook(), "", "", "Compose in New Query", compose)

		return
	}

	compose()
}

// ComposeTables focuses the editor and opens the Compose box with tables
// picked for the prompt. It goes through the app queue, so it follows the
// text of a query opened just before.
func (p *EditorPane) ComposeTables(tables []composeTable) {
	p.Focus()
	_ = p.Bridge.SendApp("composeTables", map[string]any{"tables": tables})
}

// composeHereEnabled enables the Compose commands that edit the open
// query (Compose…, Compose in Current Query…): off while it is locked.
func (s *Shell) composeHereEnabled() bool { return s.composeEnabled() && s.controls.Edit }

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
// for a later "Compose ready in …" message or format-time config lookup.
func (s *Shell) onComposeOpen(doc string) {
	d := composeDoc{key: doc}
	if s.Workspace.Tab().File != "" {
		d.path = s.Workspace.DocPath()
		s.composeIdx.record(d.path, doc)
	}

	_, d.name = s.Workspace.Heading()

	s.rememberComposeDoc(d)
}

// resolveComposeDoc returns doc's live path and display name, resolving
// library queries dynamically so banners and question dialogs follow renames
// and moves. It runs on the main thread and only takes the quick paths:
// open windows, the sidecar binding and the remembered queries. On a miss
// it returns "another query" and ok false; resolveComposeDocLater then
// finds the query off the main thread.
func (s *Shell) resolveComposeDoc(doc string) (path, name string, ok bool) {
	if s.Workspace.DocKey() == doc {
		if s.Workspace.Tab().File != "" {
			path = s.Workspace.DocPath()
		}

		_, name = s.Workspace.Heading()

		return path, name, true
	}

	for _, w := range s.windows {
		if w.Workspace.DocKey() == doc {
			if w.Workspace.Tab().File != "" {
				path = w.Workspace.DocPath()
			}

			_, name = w.Workspace.Heading()

			return path, name, true
		}
	}

	if p, n, found := quickLibraryDoc(s.Workspace, doc); found {
		return p, n, true
	}

	if i := slices.IndexFunc(s.composeDocs, func(x composeDoc) bool { return x.key == doc }); i >= 0 {
		return s.composeDocs[i].path, s.composeDocs[i].name, true
	}

	return "", "another query", false
}

// resolveComposeDocLater looks doc up in the library off the main thread
// and, when found, remembers it in composeDocs and calls fn on the main
// thread with its path and name. Nothing is called on a miss.
func (s *Shell) resolveComposeDocLater(doc string, fn func(path, name string)) {
	ws := s.Workspace
	if ws == nil {
		return
	}

	go func() {
		lib := docLibrary(ws, doc)
		if lib == nil {
			return
		}

		path, name, ok := lookupLibraryDoc(ws, lib, doc)
		if !ok {
			return
		}

		s.main(func() { // a closed window takes nothing
			s.rememberComposeDoc(composeDoc{key: doc, path: path, name: name})
			fn(path, name)
		})
	}()
}

// rememberComposeDoc keeps d as the newest of the remembered queries.
func (s *Shell) rememberComposeDoc(d composeDoc) {
	s.composeDocs = slices.DeleteFunc(s.composeDocs, func(x composeDoc) bool { return x.key == d.key })
	s.composeDocs = append(s.composeDocs, d)

	if n := len(s.composeDocs); n > maxComposeDocs {
		s.composeDocs = slices.Delete(s.composeDocs, 0, n-maxComposeDocs)
	}
}

// closeComposeDocs cancels any active Compose turn and closes question dialogs
// for the given document keys (used when queries or workbooks are trashed).
func (s *Shell) closeComposeDocs(keys ...string) {
	for _, doc := range keys {
		if doc == "" {
			continue
		}

		if s.Editor != nil && s.Editor.compose != nil {
			s.Editor.compose.CloseDoc(doc)
		}

		s.composeDocs = slices.DeleteFunc(s.composeDocs, func(x composeDoc) bool { return x.key == doc })
	}
}

// onComposeStatus tells the user about a box whose query is not shown;
// clicking the message opens that query, where the box shows the answer
// or the failure.
func (s *Shell) onComposeStatus(doc, kind, text string) {
	if s.Bar == nil {
		return
	}

	path, name, ok := s.resolveComposeDoc(doc)

	if s.Results != nil {
		s.Results.ClearProblem()
	}

	shown := s.postComposeStatus(path, name, kind, text)
	if ok {
		return
	}

	// The late name replaces only this message, while it still shows and
	// nothing was posted after it.
	posted := s.Bar.Posted()

	s.resolveComposeDocLater(doc, func(path, name string) {
		if s.Bar.Posted() == posted && s.Bar.Message().Text == shown {
			s.postComposeStatus(path, name, kind, text)
		}
	})
}

// postComposeStatus shows onComposeStatus's message for the query at path
// and returns its text.
func (s *Shell) postComposeStatus(path, name, kind, text string) string {
	var open func()
	if path != "" {
		open = func() { s.OpenQuery(path) }
	}

	m := app.NewStatus(app.StatusInfo, "Compose ready in "+name)
	if kind == "failed" {
		m = app.NewStatus(app.StatusWarning, "Compose failed in "+name+": "+text)
	}

	s.Bar.PostAction(m, open)

	return m.Text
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
