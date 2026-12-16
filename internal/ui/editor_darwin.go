//go:build darwin

package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
	"github.com/paulourio/bqlang/formatter"
	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/theme"
	"github.com/paulourio/bqui/internal/webkit"
)

const (
	editorScheme     = "bqui"
	editorURLPrefix  = "bqui://editor/"
	editorURL        = editorURLPrefix + "index.html"
	statementTimeout = 5 * time.Second
	maxConsoleLines  = 200
	focusCancelGuard = 500 * time.Millisecond
	focusNowWindow   = 2 * time.Second
)

// allowEditorNavigation restricts privileged editor and settings WKWebViews to
// bundled bqui://editor/ assets, routing clicked external https:// links to
// the system browser and refusing everything else.
func allowEditorNavigation(n webkit.Navigation) bool {
	if !n.Download && strings.HasPrefix(n.URL, editorURLPrefix) {
		return true
	}

	if n.LinkActivated && !n.Download && strings.HasPrefix(n.URL, "https://") {
		appkit.OpenURL(n.URL)
	}

	return false
}

// Change is an editor report after edits or cursor moves.
type Change struct {
	Doc  string  // key of the document it came from (Document.Key)
	Text *string // the new text; nil when only the cursor moved
	// Line and Character are the 0-based cursor position.
	Line, Character int
}

// Document is what the editor shows. Key tags the page's reports about
// it; View, if set, restores its cursor, selections, scroll and folds,
// otherwise the cursor goes to Line:Character (0-based).
type Document struct {
	Key, Text, View string
	// Path names the document's file (or a virtual file at the library
	// root); the page shows it under that file URI, so bqpls resolves the
	// file's .bqlang/config.toml. "" keeps the current model.
	Path            string
	Line, Character int
	// Locked shows the document read-only: the file is one bqui may not
	// write and the text is the file's. LockMessage is what Monaco says
	// at the cursor when an edit is refused.
	Locked      bool
	LockMessage string
}

// RunRequest is what the editor asks to run.
type RunRequest struct {
	// Doc is the document the run was requested in (Workspace.DocKey when
	// the page last showed it), which can differ from the document open
	// when the run starts: Run Statement at Cursor resolves its statement
	// first.
	Doc       string `json:"doc"`
	URI       string `json:"uri"`
	Version   int    `json:"version"`
	Text      string `json:"text"`
	Selection string `json:"selection"`
	Cursor    struct {
		Line      int `json:"line"`
		Character int `json:"character"`
	} `json:"cursor"`
	AtCursor bool `json:"atCursor"`
	// SelStart and SelEnd bound a non-empty selection (0-based).
	SelStart *lsp.Position `json:"selStart"`
	SelEnd   *lsp.Position `json:"selEnd"`

	// SQL is the text to execute: the selection, the statement at the cursor,
	// or the whole script.
	SQL string `json:"-"`
	// Kind is the bqls statement kind when a single statement was picked.
	Kind string `json:"-"`
	// Origin is where SQL starts in the document; Placed reports that it
	// is known to be right (a statement range from a stale bqpls snapshot
	// is not).
	Origin app.RunOrigin `json:"-"`
	Placed bool          `json:"-"`
	// Range is the run's span in the document (nil: the whole text);
	// Highlight asks for the visible statement mark (Run Statement at
	// Cursor).
	Range     *lsp.Range `json:"-"`
	Highlight bool       `json:"-"`
}

// EditorOptions configures the editor pane.
type EditorOptions struct {
	LSP *bqconfig.LSPOptions
	// Config is shared with the in-process bqpls, so the editor and runs
	// resolve .bqlang/config.toml from one cache.
	Config        *bqconfig.Loader
	TokenProvider catalog.TokenProvider
	Inspectable   bool
	OnRun         func(RunRequest)            // main thread
	OnCost        func(cost app.DocCost)      // main thread
	OnConsole     func(level, message string) // main thread
	// OnNote shows a short status note from the pane (main thread).
	OnNote func(text string)
	// OnChange receives edits and cursor moves (debounced; main thread).
	OnChange func(Change)
	// OnView receives a document's view state: cursor, selections, scroll
	// and folds as Monaco JSON (debounced; main thread).
	OnView func(doc, state string)
	// OnRunMarkCleared hears that the page dropped run id's marks: an edit
	// touched its lines, or the text changed under it (main thread).
	OnRunMarkCleared func(id int)
	// OnRunMarkPlaced hears where the page underlined run id's error, after
	// edits above the run moved it (1-based; main thread).
	OnRunMarkPlaced func(id int, e app.RunError)
	// ObjectAt resolves a table/view/routine/model reference at a position
	// (Go to Definition); OnOpenObject reveals "project.dataset.name".
	ObjectAt     func(text string, line, character int) (app.ObjectAt, bool)
	OnOpenObject func(ref string)
	// OnRefreshInformationSchema runs the F1 palette's "Refresh Metadata
	// from INFORMATION_SCHEMA" (main thread).
	OnRefreshInformationSchema func()
	// OnSyntax reports when the open document gains or loses its last
	// syntax error (bqpls diagnostic code "syntax"; main thread).
	OnSyntax func(hasError bool)
	// OnDiagnostics hears that bqpls published diagnostics for a
	// document, so its analysis is current (main thread).
	OnDiagnostics func(uri string)
	// OnMarkers hears that the active model or its marker set changed on
	// the page (main thread).
	OnMarkers func(uri string)
	// OnPartitionFilter hears BQP001 (missing required partition filter)
	// diagnostics for a document (main thread).
	OnPartitionFilter func(uri string, messages []string)
	// OnState hears bqpls server lifecycle transitions (main thread).
	OnState func(state editor.ServerState, detail string)
	// OnZoomScroll receives a ⌘-scroll over the editor in points
	// (positive zooms in; main thread).
	OnZoomScroll func(dy float64)
	// OnComposeOpen hears that a Compose box opened on doc; OnComposeStatus
	// that a box whose query is not shown got its answer ("ready") or
	// failed (main thread).
	OnComposeOpen   func(doc string)
	OnComposeStatus func(doc, kind, text string)
	// OnLockedEdit hears that the page refused an edit (what: insert,
	// append, compose, format, …) of locked document doc (main thread).
	OnLockedEdit func(doc, what string)
	// OnGhost receives AI completion requests and cancellations on the main thread.
	OnGhost func(string, ghostRequest)
	// OnComposeModel hears that the user switched a box to a model and
	// level; it runs on a worker goroutine and must not block.
	OnComposeModel func(agent string, p compose.Pick)
	// OnComposeWindow takes a message for the Compose window, which holds
	// a box's conversation while the agent asks (main thread).
	OnComposeWindow func(m compose.Message)
	// OnVimMode receives editor Vim mode and pending key sequence updates (main thread).
	OnVimMode func(mode, pending string)
	// OnVimNav receives Vim commands or pane/tab handoff requests from Monaco (main thread).
	OnVimNav func(VimNavEvent)
	// OnVimSave runs when :w is executed in editor Vim mode (main thread).
	OnVimSave func()
	// Post runs deferred work on the main thread (Shell.main; nil:
	// objc.Main).
	Post func(func())
	// Schedule queues the editor bridge's outbox flush on the main thread
	// and reports whether it was queued (nil: objc.MainQueued). Tests wrap
	// it to delay delivery to the page.
	Schedule func(func()) bool
	// LayoutOptions returns the open query's format options for alignment
	// while typing (nil result: bqfmt's defaults). It runs on a worker
	// goroutine and must not block for long: cache the resolution.
	LayoutOptions func() *formatter.PrintOptions
	// Stores shares the default catalog store with the other windows'
	// editors (nil: bqls makes its own).
	Stores *editor.SharedStores
	Logger *slog.Logger
}

// EditorPane is the Monaco editor hosted in a WKWebView.
type EditorPane struct {
	Web    *webkit.WebView
	Bridge *editor.Bridge

	opts      EditorOptions
	ready     chan struct{}
	readyOnce sync.Once
	// probes holds one channel per page message in probeReplies, each
	// with room for one report (deliverProbe). Fixed at construction.
	probes map[string]chan json.RawMessage

	// compose runs the Compose boxes.
	compose *compose.Controller

	// editsPending maps ApplyEdits calls awaiting the page's answer by
	// id (main thread; editor_edits_darwin.go).
	editsSeq     int
	editsPending map[int]func(editor.EditsApplied)

	// mirror is Go's copy of the shown document's text, kept from the
	// page's change reports; resync tracks Go's request for the whole
	// text when a report did not apply and holds flushes until it arrives
	// (main thread).
	mirror editor.TextMirror
	resync editor.ResyncGate

	lastGoTo [2]int // the last GoTo's line and column (main thread; smoke checks)
	lastTint [2]int // the tinted statement's first and last line (0, 0: none; smoke checks)

	focusWin            objc.ID
	focusActive         bool
	focusNowAt          time.Time
	focusCancelledUntil time.Time
	cancelEvent         objc.ID
	closed              bool
	onResponderChange   func()

	mu            sync.Mutex
	uri           string
	activeURI     string
	changes       int
	textReports   int // change reports that carried the text
	syncStats     SyncStats
	views         int
	flushes       map[int]func()
	nextFlush     int
	gutterErrors  int // lines with an error dot
	syntaxErrors  int // error markers with code "syntax"
	lintMarkers   int // other markers, at any severity (Fix All)
	objectLookups int
	objectOpens   int
	appliedTheme  string
	configured    bqconfig.LSPOptions // the options ConfigureLSP sent last (guarded by mu)
	composeDryRun bool                // test/smoke override to run Compose dry-run checks in fake mode
	consoleErrors []string
	bootError     string
	layoutStats   LayoutStats

	// layoutSlots bounds the line layouts computing at once
	// (editor_layout_darwin.go).
	layoutSlots chan struct{}
}

// NewEditorPane creates the WebView and starts the in-process bqls bridge.
func NewEditorPane(opts EditorOptions) (*EditorPane, error) {
	if opts.Post == nil {
		opts.Post = objc.Main // no window: the probe and tests
	}

	if opts.Schedule == nil {
		opts.Schedule = objc.MainQueued // app-wide: flush checks Bridge.closed
	}

	p := &EditorPane{opts: opts, ready: make(chan struct{}), probes: newProbes(), layoutSlots: make(chan struct{}, maxLayoutsInFlight)}

	web, err := webkit.New(webkit.Options{
		Scheme:      editorScheme,
		Serve:       serveEditorAsset,
		MessageName: "bqui",
		OnMessage:   func(body string) { p.Bridge.Receive(body) },
		OnDropped:   p.messageDropped,
		Inspectable: opts.Inspectable,
		Ephemeral:   true,
		Navigate:    allowEditorNavigation,
	})
	if err != nil {
		return nil, err
	}

	p.Web = web

	lspOpts := opts.LSP
	if lspOpts == nil {
		lspOpts = bqconfig.DefaultLSPOptions()
	}

	p.configured = *lspOpts

	bridge, err := editor.New(editor.Options{
		LSP:      lsp.ServerOptions{DefaultLSPOptions: lspOpts, Loader: opts.Config, TokenProvider: opts.TokenProvider, Logger: opts.Logger},
		Eval:     web.Eval,
		Schedule: opts.Schedule,
		Stores:   opts.Stores,
		OnApp:    p.onApp,
		OnDiagnostics: func(uri string, _ int) {
			if opts.OnDiagnostics != nil {
				opts.Post(func() { opts.OnDiagnostics(uri) })
			}
		},
		OnPartitionFilter: func(uri string, messages []string) {
			if opts.OnPartitionFilter != nil {
				opts.Post(func() { opts.OnPartitionFilter(uri, messages) })
			}
		},
		OnState: func(state editor.ServerState, detail string) {
			if opts.OnState != nil {
				opts.Post(func() { opts.OnState(state, detail) })
			}
		},
		OnCost: func(params json.RawMessage) {
			var c app.DocCost
			if json.Unmarshal(params, &c) == nil && opts.OnCost != nil {
				opts.Post(func() { opts.OnCost(c) })
			}
		},
		Logger: opts.Logger,
	})
	if err != nil {
		web.Close()

		return nil, err
	}

	p.Bridge = bridge
	web.Load(editorURL)

	return p, nil
}

func serveEditorAsset(_, path string) webkit.Response {
	a, err := editor.Open(path)
	if err != nil {
		return webkit.Response{Status: http.StatusNotFound, ContentType: "text/plain", Body: []byte(err.Error())}
	}

	return webkit.Response{Status: http.StatusOK, ContentType: a.ContentType, Body: a.Body}
}

// SetText replaces the editor contents (queued until the page is ready).
func (p *EditorPane) SetText(text string) {
	_ = p.Bridge.SendApp("setText", map[string]string{"text": text})
}

// SetTheme compiles a theme for Monaco and applies it (and its fonts).
func (p *EditorPane) SetTheme(t *theme.Theme) {
	_ = p.Bridge.SendApp("setTheme", themePayload(t))
}

// themePayload is a theme as the Monaco pages take it: the editor and the
// Settings window's TOML view.
func themePayload(t *theme.Theme) map[string]any {
	lig := t.Fonts.Ligatures == nil || *t.Fonts.Ligatures

	return map[string]any{
		"light": theme.Monaco(t.Light, false), "dark": theme.Monaco(t.Dark, true),
		"mode": string(t.Appearance), "fontSize": t.Fonts.Editor(appkit.UIFontSize()), "ligatures": lig,
	}
}

// onZoomScroll passes a ⌘-scroll the page reported to OnZoomScroll.
func (p *EditorPane) onZoomScroll(params json.RawMessage) {
	var z struct {
		DY float64 `json:"dy"`
	}

	if json.Unmarshal(params, &z) == nil && p.opts.OnZoomScroll != nil {
		p.opts.OnZoomScroll(z.DY)
	}
}

// SetFontSize changes the editor's font size (the zoomed theme size).
func (p *EditorPane) SetFontSize(size float64) {
	if size > 0 {
		_ = p.Bridge.SendApp("setFontSize", map[string]any{"fontSize": size})
	}
}

// AppliedTheme is the Monaco theme the page last applied (smoke checks).
func (p *EditorPane) AppliedTheme() string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.appliedTheme
}

// SetTextAt replaces the contents and places the cursor (0-based), without
// reporting a change. The document key is unchanged.
func (p *EditorPane) SetTextAt(text string, line, character int) {
	_ = p.Bridge.SendApp("setText", map[string]any{"text": text, "line": line, "character": character})
}

// SetDocument shows another document. The page first sends its pending
// reports for the current one.
//
// With a path, setText swaps the editor's model, so it is sent with
// SendAppYield: two swaps in one page task make Monaco's word highlighter
// (whose pending request is a static WordHighlighter.query shared by all
// models) log "Unexpected error during occurrence request". Every model
// swap must go through SendAppYield.
func (p *EditorPane) SetDocument(d Document) {
	p.mu.Lock()
	// The page retains the model when the path is empty or the same.
	// In that case Monaco need not send another gutter/model report.
	if d.Path != "" && !editor.SamePath(p.activeURI, d.Path) {
		p.activeURI = ""
	}
	p.mu.Unlock()

	send := p.Bridge.SendApp
	if d.Path != "" {
		send = p.Bridge.SendAppYield
	}

	if err := send("setText", map[string]any{
		"text": d.Text, "doc": d.Key, "path": d.Path, "view": d.View, "line": d.Line, "character": d.Character,
		"locked": d.Locked, "lockMessage": d.LockMessage,
	}); err != nil {
		msg := "Could not display the selected document: " + err.Error()
		_ = send("setText", map[string]any{
			"text": "", "doc": d.Key, "path": d.Path,
			"locked": true, "lockMessage": msg,
		})
		if p.opts.OnNote != nil {
			p.opts.OnNote(msg)
		}
	}
}

// Flush asks the page to send its pending reports (debounced edits and
// view state) and calls done on the main thread once they arrived. done
// is never called if the page does not answer; callers wait with a
// timeout.
func (p *EditorPane) Flush(done func()) {
	p.flush("", false, done)
}

// FlushForSave is Flush for an explicit Save: when trim is true, the page
// trims trailing spaces and tabs from doc before flushing its reports.
func (p *EditorPane) FlushForSave(doc string, trim bool, done func()) {
	p.flush(doc, trim, done)
}

func (p *EditorPane) flush(doc string, trim bool, done func()) {
	p.mu.Lock()
	if p.flushes == nil {
		p.flushes = map[int]func(){}
	}

	p.nextFlush++
	id := p.nextFlush
	p.flushes[id] = done
	p.mu.Unlock()

	payload := map[string]any{"id": id}
	if trim {
		payload["trim"] = true
		if doc != "" {
			payload["doc"] = doc
		}
	}

	_ = p.Bridge.SendApp("flush", payload)
}

// TrimTrailingWhitespace asks the page to remove trailing spaces and tabs
// from each line of doc as one undoable edit (used when a save path trims
// after a confirmation dialog or Save As).
func (p *EditorPane) TrimTrailingWhitespace(doc string) {
	_ = p.Bridge.SendApp("trimTrailingWhitespace", map[string]string{"doc": doc})
}

// SyncStats counts how change reports carried the text (smoke checks and
// the profile): whole, as edits, and as edits that did not apply, after
// which Go asked the page for the whole text.
type SyncStats struct {
	Full, Delta, Resyncs int
}

func (p *EditorPane) onChanged(params json.RawMessage) {
	r, err := p.mirror.Receive(params)
	if err != nil && !r.Resync {
		fmt.Fprintln(os.Stderr, "bqui editor:", err)

		return
	}

	p.mu.Lock()
	p.changes++

	switch {
	case r.Full:
		p.textReports++
		p.syncStats.Full++
	case r.Text != nil:
		p.textReports++
		p.syncStats.Delta++
	case r.Resync:
		p.textReports++
		p.syncStats.Resyncs++
	}
	p.mu.Unlock()

	if r.Resync {
		fmt.Fprintln(os.Stderr, "bqui editor: asking for the whole text:", err)

		if p.resync.Request(r.Doc, time.Now()) {
			p.askResync(r.Doc)
		}
	}

	if p.opts.OnChange != nil {
		p.opts.OnChange(Change{Doc: r.Doc, Text: r.Text, Line: r.Line, Character: r.Character})
	}

	// The whole text is in Go again: flushes held for it run now, after
	// the workspace has it.
	if r.Full {
		runAll(p.resync.Release())
	}
}

// messageDropped answers a page message the web view dropped over its
// size limit (webkit.MaxMessageUnits): it may have been an edit report,
// so Go's copy of the text, and with it bqls', may be behind the page.
// The pane forgets its copy, asks for the whole text again, and says so
// (OnNote). Main thread.
func (p *EditorPane) messageDropped(units uint64) {
	doc := p.mirror.Doc()
	p.mirror.Forget() // the next edit report resyncs too

	if doc != "" && p.resync.Request(doc, time.Now()) {
		p.askResync(doc)
	}

	if p.opts.OnNote != nil {
		p.opts.OnNote(fmt.Sprintf("The editor sent a message too large to read (%d characters); its text is being read again.", units))
	}
}

// askResync asks the page for doc's whole text and checks back after
// editor.ResyncRetryAfter, asking again if no answer came; the gate
// bounds how often (editor.MaxResyncAsks).
func (p *EditorPane) askResync(doc string) {
	if p.closed {
		return
	}

	_ = p.Bridge.SendApp("resendText", map[string]string{"doc": doc})

	appkit.After(editor.ResyncRetryAfter.Seconds(), func() { // the guard: p.closed below
		if p.closed {
			return
		}

		now := time.Now()

		if again, ok := p.resync.Overdue(now); ok {
			fmt.Fprintf(os.Stderr, "bqui editor: no answer for the whole text of %q, asking again\n", again)
			p.askResync(again)

			return
		}

		if p.resync.GaveUp(now) {
			p.resyncGaveUp(doc)
		}
	})
}

// resyncGaveUpNote says the editor's text could not be read again: Go's
// copy, which Save, Run and the language server use, stays as it last
// was.
const resyncGaveUpNote = "This query's text is too large to read from the editor; Save, Run and completions use the last text bqui read, which may miss recent edits."

// resyncGaveUp ends a request for doc's whole text that the page never
// answered: the held flushes run with the text Go has, rather than wait
// for their callers' timeouts, and a note says why. The next edit report
// asks again.
func (p *EditorPane) resyncGaveUp(doc string) {
	fmt.Fprintf(os.Stderr, "bqui editor: no answer for the whole text of %q after %d asks, giving up\n", doc, editor.MaxResyncAsks)
	runAll(p.resync.Release())

	if p.opts.OnNote != nil {
		p.opts.OnNote(resyncGaveUpNote)
	}
}

// onResent ends a resync: the page sent the document's whole text before
// this answer, or no longer shows it. Flushes held meanwhile run now.
func (p *EditorPane) onResent(params json.RawMessage) {
	var a struct {
		Doc string `json:"doc"`
		OK  bool   `json:"ok"`
	}

	if json.Unmarshal(params, &a) != nil {
		return
	}

	if !a.OK {
		fmt.Fprintf(os.Stderr, "bqui editor: no whole text for %q, another document is shown: its last edits are lost\n", a.Doc)
	}

	runAll(p.resync.Answered(a.Doc))
}

func runAll(fns []func()) {
	for _, f := range fns {
		f()
	}
}

// SyncStats returns the change report counts (smoke checks, profile).
func (p *EditorPane) SyncStats() SyncStats {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.syncStats
}

// ForgetMirror drops Go's copy of the text, so the next edit report
// takes the resync path (smoke checks). Main thread.
func (p *EditorPane) ForgetMirror() { p.mirror.Forget() }

func (p *EditorPane) onView(params json.RawMessage) {
	var v struct {
		Doc   string `json:"doc"`
		State string `json:"state"`
	}

	if json.Unmarshal(params, &v) != nil {
		return
	}

	p.mu.Lock()
	p.views++
	p.mu.Unlock()

	if p.opts.OnView != nil {
		p.opts.OnView(v.Doc, v.State)
	}
}

func (p *EditorPane) onFlushed(params json.RawMessage) {
	var f struct {
		ID int `json:"id"`
	}

	_ = json.Unmarshal(params, &f)

	p.mu.Lock()
	done := p.flushes[f.ID]
	delete(p.flushes, f.ID)
	p.mu.Unlock()

	if done == nil {
		return
	}

	// The flushed edits did not apply: wait for the whole text, or Save,
	// quit and close would miss them. Callers bound the wait.
	if !p.resync.Hold(done) {
		done()
	}
}

// Reports counts change reports, those that carried the text, and view
// state reports (smoke checks).
func (p *EditorPane) Reports() (changes, withText, views int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.changes, p.textReports, p.views
}

// Changes counts change reports from the page (smoke checks).
func (p *EditorPane) Changes() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.changes
}

// InsertText inserts text at the cursor (replacing the selection).
func (p *EditorPane) InsertText(text string) {
	_ = p.Bridge.SendApp("insertText", map[string]string{"text": text})
}

// InsertReference inserts the catalog object id (project.dataset.name) at
// the cursor, in the form the text around the cursor asks for: a query on
// it in an empty document when table is set, the bare name closing an open
// backtick or single quote, otherwise the name in backticks (Telescope's
// ⌘I; referenceEdit in bqui-editor.js).
func (p *EditorPane) InsertReference(id string, table bool) {
	_ = p.Bridge.SendApp("insertReference", map[string]any{"id": id, "table": table})
}

// AppendText appends a statement at the end of the buffer and selects it.
func (p *EditorPane) AppendText(text string) {
	_ = p.Bridge.SendApp("appendText", map[string]string{"text": text})
}

// ReplaceText replaces document doc's whole text as one undoable edit (a
// snapshot restore). The page ignores it if another document is shown by
// then, or the editor is read-only.
func (p *EditorPane) ReplaceText(doc, text string) {
	_ = p.Bridge.SendApp("replaceText", map[string]string{"doc": doc, "text": text})
}

// ConfigureLSP sends bqls the options bqui controls. bqls replaces its
// client settings on every notification, so all of them are sent each time.
func (p *EditorPane) ConfigureLSP(o *bqconfig.LSPOptions) {
	p.mu.Lock()
	p.configured = *o
	p.mu.Unlock()

	settings := map[string]any{
		"default_project": o.DefaultProject, "bigquery_api_enabled": o.BigQueryAPIEnabled,
		"default_dataset":                               o.DefaultDataset,
		"external_information_schema_columns_id":        o.ExternalInfoSchemaColumnsID,
		"external_information_schema_columns_partition": o.ExternalInfoSchemaColumnsPartition,
	}

	if o.CacheDir != "" {
		settings["cache_dir"] = o.CacheDir
	}

	if o.CostWarningThresholdUSD > 0 {
		settings["cost_warning_threshold_usd"] = o.CostWarningThresholdUSD
	}

	if o.GcloudPath != "" {
		settings["gcloud_path"] = o.GcloudPath
	}

	_ = p.Bridge.Notify("workspace/didChangeConfiguration", map[string]any{"settings": map[string]any{"bqpls": settings}})
}

// Configured returns the options ConfigureLSP sent bqls last. Safe from any
// goroutine.
func (p *EditorPane) Configured() bqconfig.LSPOptions {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.configured
}

// SetComposeDryRunForTest forces Compose's BigQuery dry-run check on or off
// during fake-backend tests and smoke checks.
func (p *EditorPane) SetComposeDryRunForTest(on bool) {
	p.mu.Lock()
	p.composeDryRun = on
	p.mu.Unlock()
}

func (p *EditorPane) composeDryRunForTest() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.composeDryRun
}

// RequestRun asks the page for the current text/selection and triggers OnRun.
func (p *EditorPane) RequestRun(atCursor bool) {
	p.Web.Eval(fmt.Sprintf("window.bqui&&window.bqui.requestRun(%t)", atCursor))
}

// RunWhole runs the whole text of document doc (a Document.Key) through
// the normal Run path, ignoring any selection. Unlike RequestRun it is
// queued in order with SetDocument, so it can follow a document switch;
// the page ignores it if another document is shown by then.
func (p *EditorPane) RunWhole(doc string) {
	_ = p.Bridge.SendApp("runWhole", map[string]string{"doc": doc})
}

// Action runs a Monaco editor action by ID (e.g. "actions.find").
func (p *EditorPane) Action(id string) {
	p.Focus()
	// Through the app queue, so the action runs after earlier setText /
	// insertText messages (Eval would overtake them).
	_ = p.Bridge.SendApp("runAction", map[string]string{"id": id})
}

// Format formats the document through bqls (bqfmt).
func (p *EditorPane) Format() {
	p.Web.Eval("window.bqui&&window.bqui.format()")
}

// FixAll applies bqpls' safe lint fixes to the document.
func (p *EditorPane) FixAll() {
	p.Web.Eval("window.bqui&&window.bqui.fixAll()")
}

// AllowFocus clears any active post-cancel focus guard so an intentional
// Go-initiated makeFirstResponder: targeting the editor succeeds even within
// focusCancelGuard of focus leaving the editor.
func (p *EditorPane) AllowFocus() {
	p.focusCancelledUntil = time.Time{}
}

// Focus moves keyboard focus into Monaco.
func (p *EditorPane) Focus() {
	p.AllowFocus()
	p.focusActive = true
	objc.Msg(objc.Msg(p.Web.View, "window"), "makeFirstResponder:", p.Web.View)
	_ = p.Bridge.SendApp("focus", nil)
}

// CancelFocus revokes any pending wantFocus/focusNow request in the page so
// Monaco cannot steal native first responder after focus has moved elsewhere.
func (p *EditorPane) CancelFocus() {
	if p.closed {
		return
	}

	if p.Web != nil {
		p.Web.Eval("window.bqui&&window.bqui.cancelFocus&&window.bqui.cancelFocus()")
	}

	if p.Bridge != nil {
		_ = p.Bridge.SendApp("cancelFocus", nil)
	}
}

// WatchFocus hooks win's makeFirstResponder: so moving native focus away from
// p.Web.View immediately cancels any in-flight Monaco focus handshake and
// rejects stale asynchronous WebKit IPC focus steals.
func (p *EditorPane) WatchFocus(win objc.ID) {
	if win == objc.Nil || p.focusWin == win {
		return
	}

	p.unwatchFocus()

	p.focusWin = win
	p.focusActive = p.hasViewFirstResponder(win)
	appkit.SetFirstResponderHook(win, p.allowFirstResponder, func() {
		p.onFirstResponderChanged(win)
	})
}

func (p *EditorPane) unwatchFocus() {
	if p.focusWin == objc.Nil {
		return
	}

	appkit.SetFirstResponderHook(p.focusWin, nil, nil)
	p.focusWin = objc.Nil
}

func (p *EditorPane) isViewOrDescendant(v objc.ID) bool {
	if v == objc.Nil || p.Web == nil || p.Web.View == objc.Nil {
		return false
	}

	return objc.Send[bool](v, "isKindOfClass:", objc.Cls("NSView")) &&
		objc.Send[bool](v, "isDescendantOf:", p.Web.View)
}

func (p *EditorPane) allowFirstResponder(responder objc.ID) bool {
	if p.closed || p.focusCancelledUntil.IsZero() || !time.Now().Before(p.focusCancelledUntil) {
		return true
	}

	if !p.isViewOrDescendant(responder) {
		return true
	}

	if ev := objc.Msg(appkit.SharedApplication(), "currentEvent"); ev != objc.Nil && ev != p.cancelEvent {
		switch objc.Send[uint64](ev, "type") {
		case appkit.EventLeftMouseDown, appkit.EventRightMouseDown, appkit.EventOtherMouseDown, appkit.EventKeyDown:
			p.focusCancelledUntil = time.Time{}

			return true
		}
	}

	return false
}

func (p *EditorPane) onFirstResponderChanged(win objc.ID) {
	if p.closed || win == objc.Nil || p.Web == nil || p.Web.View == objc.Nil {
		return
	}

	if p.hasViewFirstResponder(win) {
		p.focusActive = true
		if p.onResponderChange != nil {
			p.onResponderChange()
		}

		return
	}

	if p.focusActive {
		p.focusActive = false
		p.CancelFocus()

		if !p.focusNowAt.IsZero() && time.Since(p.focusNowAt) < focusNowWindow {
			p.focusCancelledUntil = time.Now().Add(focusCancelGuard)
			p.cancelEvent = objc.Msg(appkit.SharedApplication(), "currentEvent")
		}
	}

	if p.onResponderChange != nil {
		p.onResponderChange()
	}
}

func (p *EditorPane) hasViewFirstResponder(win objc.ID) bool {
	if win == objc.Nil {
		return false
	}

	return p.isViewOrDescendant(objc.Msg(win, "firstResponder"))
}

// onWantFocus answers the page's request to focus Monaco for the app
// (takeFocus in bqui-editor.js): focusNow, only while the web view is
// still the first responder of the key window (or when no window is key).
// Main thread (the page's messages).
func (p *EditorPane) onWantFocus(params json.RawMessage) {
	var r struct {
		Seq int `json:"seq"`
	}

	if json.Unmarshal(params, &r) != nil {
		return
	}

	if !p.HasFirstResponder() {
		p.focusActive = false
		p.CancelFocus()

		return
	}

	p.focusActive = true
	p.focusNowAt = time.Now()
	_ = p.Bridge.SendApp("focusNow", map[string]int{"seq": r.Seq})
}

// HasFirstResponder reports whether the web view, or a view inside it, is
// the first responder of its window (when that window is key, or when no
// window is key). Main thread.
func (p *EditorPane) HasFirstResponder() bool {
	win := objc.Msg(p.Web.View, "window")
	if win == objc.Nil {
		return false
	}

	if kw := objc.Msg(appkit.SharedApplication(), "keyWindow"); kw != objc.Nil && kw != win {
		return false
	}

	return p.hasViewFirstResponder(win)
}

// GoTo moves the cursor to a 1-based line and column, scrolls it into view
// and focuses the editor.
func (p *EditorPane) GoTo(line, column int) { p.reveal(line, column, true, false) }

// GoToNearTop moves the cursor to a 1-based line and column, scrolls it near
// the top of the viewport and focuses the editor.
func (p *EditorPane) GoToNearTop(line, column int) { p.reveal(line, column, true, true) }

// Reveal moves the cursor to a 1-based line and column and scrolls it into
// view without taking keyboard focus away from the active native control.
func (p *EditorPane) Reveal(line, column int) { p.reveal(line, column, false, false) }

// RevealNearTop moves the cursor to a 1-based line and column and scrolls it
// near the top of the viewport without taking keyboard focus away from the
// active native control.
func (p *EditorPane) RevealNearTop(line, column int) { p.reveal(line, column, false, true) }

func (p *EditorPane) reveal(line, column int, focus, nearTop bool) {
	p.lastGoTo = [2]int{line, column}
	if focus {
		p.AllowFocus()
		p.focusActive = true
		objc.Msg(objc.Msg(p.Web.View, "window"), "makeFirstResponder:", p.Web.View)
	}

	msg := map[string]any{"line": line, "column": column}
	if !focus {
		msg["focus"] = false
	}

	if nearTop {
		msg["nearTop"] = true
	}

	_ = p.Bridge.SendApp("reveal", msg)
}

// LastGoTo is the position the last GoTo asked for (smoke checks).
func (p *EditorPane) LastGoTo() (line, column int) { return p.lastGoTo[0], p.lastGoTo[1] }

// WaitReady blocks until Monaco is loaded or timeout elapses.
func (p *EditorPane) WaitReady(timeout time.Duration) bool {
	select {
	case <-p.ready:
		return true
	case <-time.After(timeout):
		return false
	}
}

// RunSelfTest makes the page exercise completion, markers and semantic
// tokens, and waits for its report (smoke tests). Call from a worker goroutine.
func (p *EditorPane) RunSelfTest(sql string, line, column int, timeout time.Duration) (json.RawMessage, error) {
	js := fmt.Sprintf("window.bqui.selfTest(%s,%d,%d)", mustJSON(sql), line, column)
	p.opts.Post(func() { p.Web.Eval(js) })

	select {
	case r := <-p.reply("selftest"):
		return r, nil
	case <-time.After(timeout):
		return nil, errors.New("editor self-test timed out")
	}
}

// ProbeContextMenu opens the editor's context menu and returns how it is
// styled (smoke checks). The menu stays open until CloseContextMenu.
func (p *EditorPane) ProbeContextMenu(timeout time.Duration) (json.RawMessage, error) {
	p.opts.Post(func() { p.Web.Eval("window.bqui.menuProbe()") })

	select {
	case r := <-p.reply("menuProbe"):
		return r, nil
	case <-time.After(timeout):
		return nil, errors.New("editor context menu probe timed out")
	}
}

// ProbeOptions reports the live Monaco options set from [ui.editor] and the
// model URI (smoke checks).
func (p *EditorPane) ProbeOptions(timeout time.Duration) (json.RawMessage, error) {
	p.opts.Post(func() { _ = p.Bridge.SendApp("probeOptions", nil) })

	select {
	case r := <-p.reply("optionsProbe"):
		return r, nil
	case <-time.After(timeout):
		return nil, errors.New("editor options probe timed out")
	}
}

// ProbeLSP makes the page accept a completion after a typed prefix, list
// the quick fixes for a finding with code fixCode in fixSQL, and run Fix
// All, then restores the text (smoke checks). Call from a worker goroutine.
func (p *EditorPane) ProbeLSP(fixSQL, fixCode string, timeout time.Duration) (json.RawMessage, error) {
	js := fmt.Sprintf("window.bqui.lspProbe(%s,%s)", mustJSON(fixSQL), mustJSON(fixCode))
	p.opts.Post(func() { p.Web.Eval(js) })

	select {
	case r := <-p.reply("lspProbe"):
		return r, nil
	case <-time.After(timeout):
		return nil, errors.New("editor LSP probe timed out")
	}
}

// ProbeCompletion types text into an empty document, accepts the first
// completion and returns the labels offered and the resulting text, then
// restores the document (smoke checks). Call from a worker goroutine.
func (p *EditorPane) ProbeCompletion(text string, timeout time.Duration) (json.RawMessage, error) {
	p.opts.Post(func() { _ = p.Bridge.SendApp("completionProbe", map[string]string{"text": text}) })

	select {
	case r := <-p.reply("completionProbe"):
		return r, nil
	case <-time.After(timeout):
		return nil, errors.New("editor completion probe timed out")
	}
}

// ProbeTableCompletion sets prefix in the editor, types each step key by key
// and returns the suggestion labels shown after each step, then restores the
// document (smoke checks). Call from a worker goroutine.
func (p *EditorPane) ProbeTableCompletion(prefix string, steps []string, timeout time.Duration) (json.RawMessage, error) {
	p.opts.Post(func() {
		_ = p.Bridge.SendApp("tableCompletionProbe", map[string]any{"prefix": prefix, "steps": steps})
	})

	select {
	case r := <-p.reply("tableCompletionProbe"):
		return r, nil
	case <-time.After(timeout):
		return nil, errors.New("editor table completion probe timed out")
	}
}

// CloseContextMenu dismisses the editor's context menu.
func (p *EditorPane) CloseContextMenu() { p.Web.Eval("window.bqui.closeMenu()") }

// Diagnostics returns console errors and the boot error seen so far.
func (p *EditorPane) Diagnostics() (consoleErrors []string, bootError string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]string(nil), p.consoleErrors...), p.bootError
}

// onGutter records how many lines carry an error dot, how many syntax
// errors the document has, how many other markers, and the active model URI.
func (p *EditorPane) onGutter(params json.RawMessage) {
	var g struct {
		URI          string `json:"uri"`
		ErrorLines   int    `json:"errorLines"`
		SyntaxErrors int    `json:"syntaxErrors"`
		LintMarkers  int    `json:"lintMarkers"`
	}

	if json.Unmarshal(params, &g) != nil {
		return
	}

	p.mu.Lock()
	p.gutterErrors = g.ErrorLines
	had := p.syntaxErrors > 0
	p.syntaxErrors = g.SyntaxErrors
	p.lintMarkers = g.LintMarkers
	if g.URI != "" {
		p.activeURI = g.URI
	}
	uri := p.activeURI
	p.mu.Unlock()

	if has := g.SyntaxErrors > 0; has != had && p.opts.OnSyntax != nil {
		p.opts.OnSyntax(has)
	}

	if p.opts.OnMarkers != nil {
		p.opts.OnMarkers(uri)
	}
}

// ActiveURI returns the page's currently displayed model URI, or "" before
// the first model report after SetDocument.
func (p *EditorPane) ActiveURI() string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.activeURI
}

// SyntaxErrors is the number of syntax error markers in the open document
// (smoke checks).
func (p *EditorPane) SyntaxErrors() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.syntaxErrors
}

// LintMarkers is the number of markers in the open document other than
// syntax errors, at any severity: what Fix All may fix.
func (p *EditorPane) LintMarkers() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.lintMarkers
}

// GutterErrors is the number of lines marked with an error dot (smoke checks).
func (p *EditorPane) GutterErrors() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.gutterErrors
}

// Close stops bqls, takes the web view out of its window and detaches the
// page (webkit.WebView.Close), so the view and its WebKit process go even
// while views around it live on, and nothing evaluates in it (main thread).
func (p *EditorPane) Close() error {
	p.closed = true
	p.unwatchFocus()

	err := p.Bridge.Close()

	if p.Web.View != objc.Nil {
		objc.Msg(p.Web.View, "removeFromSuperview")
	}

	p.Web.Close()

	return err
}

func (p *EditorPane) onApp(method string, params json.RawMessage) {
	switch method {
	case "ready":
		var r struct {
			URI string `json:"uri"`
		}

		_ = json.Unmarshal(params, &r)

		p.mu.Lock()
		p.uri = r.URI
		p.mu.Unlock()
		p.readyOnce.Do(func() { close(p.ready) })
		// A (re)loaded page answers no earlier request; its first report
		// carries the whole text.
		runAll(p.resync.Release())
	case "run":
		var req RunRequest
		if err := json.Unmarshal(params, &req); err == nil {
			p.resolveRun(req)
		}
	case "changed":
		p.onChanged(params)
	case "lineLayout":
		p.onLineLayout(params)
	case "wantFocus":
		p.onWantFocus(params)
	case "view":
		p.onView(params)
	case "flushed":
		p.onFlushed(params)
	case "resent":
		p.onResent(params)
	case "ghostAI", "ghostCancel", "ghostHint":
		p.receiveGhost(method, params)
	case "compose", "composeProbe", "composeStatus":
		p.onCompose(method, params)
	case "objectAt":
		p.mu.Lock()
		p.objectLookups++
		p.mu.Unlock()
		p.resolveObject(params)
	case "openObject":
		var o struct {
			Ref string `json:"ref"`
		}

		p.mu.Lock()
		p.objectOpens++
		p.mu.Unlock()

		if json.Unmarshal(params, &o) == nil && p.opts.OnOpenObject != nil {
			p.opts.OnOpenObject(o.Ref)
		}
	case "refreshInformationSchema":
		if p.opts.OnRefreshInformationSchema != nil {
			p.opts.OnRefreshInformationSchema()
		}
	case "themeApplied":
		var t struct {
			Theme string `json:"theme"`
		}

		if json.Unmarshal(params, &t) == nil {
			p.mu.Lock()
			p.appliedTheme = t.Theme
			p.mu.Unlock()
		}
	case "gutter":
		p.onGutter(params)
	case "zoomScroll":
		p.onZoomScroll(params)
	case "readClipboard":
		// The page asks for the pasteboard instead of reading it itself:
		// WebKit guards navigator.clipboard reads with its own Paste button.
		var r struct {
			ID int `json:"id"`
		}

		if json.Unmarshal(params, &r) == nil {
			_ = p.Bridge.SendApp("clipboardText", map[string]any{"id": r.ID, "text": appkit.PasteboardString()})
		}
	case "writeClipboard":
		// WKWebView on a custom URL scheme blocks navigator.clipboard.writeText;
		// route clipboard writes directly to NSPasteboard.
		var w struct {
			Text string `json:"text"`
		}

		if json.Unmarshal(params, &w) == nil && len(w.Text) <= store.MaxQueryBytes {
			appkit.CopyToPasteboard(w.Text)
		}
	case "optionsProbe", "menuProbe", "completionProbe", "tableCompletionProbe", "lspProbe", "selftest",
		"runMarkProbe", "undoProbe", "keyProbe", "focusRuleProbe", "syncProbe", "alignProbe", "dropProbe",
		"referenceProbe":
		deliverProbe(p.reply(method), params)
	case "editsApplied":
		p.onEditsApplied(params)
	case "lockedEdit":
		var e struct {
			Doc  string `json:"doc"`
			What string `json:"what"`
		}

		if json.Unmarshal(params, &e) == nil && p.opts.OnLockedEdit != nil {
			p.opts.OnLockedEdit(e.Doc, e.What)
		}
	case "catalogSearchDone":
		slog.Debug("editor: live catalog search done", "page", string(params))
		deliverProbe(p.reply(method), params)
	case "runMarkCleared":
		p.onRunMarkCleared(params)
	case "runMarkPlaced":
		p.onRunMarkPlaced(params)
	case "vimMode", "vimNav", "vimSave":
		p.onVimApp(method, params)
	case "console":
		p.console(params)
	case "bootError":
		var e struct {
			Message string `json:"message"`
		}

		_ = json.Unmarshal(params, &e)

		p.mu.Lock()
		p.bootError = e.Message
		p.mu.Unlock()
		fmt.Fprintln(os.Stderr, "bqui editor: boot error:", e.Message)
	}
}

// VimNavEvent carries a Vim command or pane/tab handoff emitted by the SQL editor.
type VimNavEvent struct {
	Action string `json:"action"`
	Dir    string `json:"dir"`
	Leader string `json:"leader"`
	Word   string `json:"word"`
	Count  int    `json:"count"`
}

func (p *EditorPane) onVimApp(method string, params json.RawMessage) {
	switch method {
	case "vimMode":
		var v struct {
			Mode    string `json:"mode"`
			Pending string `json:"pending"`
		}

		if json.Unmarshal(params, &v) == nil && p.opts.OnVimMode != nil {
			p.opts.OnVimMode(v.Mode, v.Pending)
		}
	case "vimNav":
		var v VimNavEvent

		if json.Unmarshal(params, &v) == nil && p.opts.OnVimNav != nil {
			p.opts.OnVimNav(v)
		}
	case "vimSave":
		if p.opts.OnVimSave != nil {
			p.opts.OnVimSave()
		}
	}
}

func (p *EditorPane) console(params json.RawMessage) {
	var c struct {
		Level string `json:"level"`
		Msg   string `json:"msg"`
	}

	if json.Unmarshal(params, &c) != nil {
		return
	}

	if c.Level == "error" {
		p.mu.Lock()
		if len(p.consoleErrors) < maxConsoleLines {
			p.consoleErrors = append(p.consoleErrors, c.Msg)
		}
		p.mu.Unlock()
	}

	if p.opts.OnConsole != nil {
		p.opts.OnConsole(c.Level, c.Msg)
	}
}

// resolveRun decides what to execute. Statement-at-cursor needs a bqls round
// trip, so it runs on a worker goroutine and hops back to the main thread.
func (p *EditorPane) resolveRun(req RunRequest) {
	switch {
	case req.Selection != "":
		req.SQL = req.Selection
		if req.SelStart != nil && req.SelEnd != nil {
			req.Origin = app.RunOrigin{Line: req.SelStart.Line, Character: req.SelStart.Character}
			req.Range = &lsp.Range{Start: *req.SelStart, End: *req.SelEnd}
			req.Placed = true
		}
	case !req.AtCursor:
		req.SQL, req.Placed = req.Text, true
	default:
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), statementTimeout)
			defer cancel()

			sts, err := p.Bridge.Statements(ctx, req.URI)
			if st, ok := editor.StatementAt(sts, req.Text, req.Cursor.Line, req.Cursor.Character); err == nil && ok {
				req.SQL, req.Kind = st.Text, string(st.Kind)
				req.Origin = app.RunOrigin{Line: st.Range.Start.Line, Character: st.Range.Start.Character}
				// bqpls' snapshot can lag the editor: place the run only
				// when the statement is where its range says.
				off, ok := app.OffsetAt(req.Text, st.Range.Start.Line, st.Range.Start.Character)
				if ok && strings.HasPrefix(req.Text[off:], st.Text) {
					rng := st.Range
					req.Range, req.Placed, req.Highlight = &rng, true, true
				}
			} else if editor.OnlyComments(req.Text) {
				req.SQL, req.Placed = "", true // "Nothing to run.", as for an empty document
			} else {
				req.SQL, req.Placed = req.Text, true
			}

			p.opts.Post(func() { p.deliverRun(req) })
		}()

		return
	}

	p.deliverRun(req)
}

func (p *EditorPane) deliverRun(req RunRequest) {
	if p.opts.OnRun != nil {
		p.opts.OnRun(req)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)

	return string(b)
}

// resolveObject answers the page's definition lookup.
func (p *EditorPane) resolveObject(params json.RawMessage) {
	var q struct {
		ID        int    `json:"id"`
		Text      string `json:"text"`
		Line      int    `json:"line"`
		Character int    `json:"character"`
	}

	if json.Unmarshal(params, &q) != nil {
		return
	}

	reply := map[string]any{"id": q.ID}

	if p.opts.ObjectAt != nil {
		if o, ok := p.opts.ObjectAt(q.Text, q.Line, q.Character); ok {
			reply["ref"] = o.Ref.Project + "." + o.Ref.Dataset + "." + o.Ref.Table
			reply["line"], reply["start"], reply["end"] = o.Line, o.Start, o.End
		}
	}

	_ = p.Bridge.SendApp("objectAt", reply)
}

// GoToDefinition runs Monaco's Go to Definition at the cursor.
func (p *EditorPane) GoToDefinition() { p.Action("editor.action.revealDefinition") }

// ShowHover opens or focuses Monaco's hover popup at the cursor, even when
// [ui.editor] hover is false. Unlike Action, it does not send a separate
// "focus" message that would pull focus back from the hover widget when a
// second ⌃J focuses it.
func (p *EditorPane) ShowHover() {
	_ = p.Bridge.SendApp("runAction", map[string]string{"id": "editor.action.showHover"})
}

// AskGhostText asks the AI source for ghost text at the cursor
// (bqui-ghost.js), as in on-request mode.
func (p *EditorPane) AskGhostText() { p.Action("bqui.askGhostText") }

// ObjectRequests counts definition lookups and opens from the page (smoke).
func (p *EditorPane) ObjectRequests() (lookups, opens int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.objectLookups, p.objectOpens
}

// SetLock locks (or unlocks) document doc in place: its file's
// permission changed, or edits unlocked it. The page ignores it when
// another document shows by then.
func (p *EditorPane) SetLock(doc string, locked bool, message string) {
	_ = p.Bridge.SendApp("setLock", map[string]any{"doc": doc, "locked": locked, "message": message})
}

// SetPath renames the shown document's model after its file moved, keeping
// the text and the view state. The page swaps to a new model, so this
// yields like SetDocument with a path (see there).
func (p *EditorPane) SetPath(path string) {
	_ = p.Bridge.SendAppYield("setPath", map[string]string{"path": path})
}

// StartRunMark marks the span a run executes (nil: the whole text) in the
// page, provided the text is still at version; highlight shows it (Run
// Statement at Cursor). Queued in order with setText.
func (p *EditorPane) StartRunMark(id, version int, r *lsp.Range, highlight bool) {
	_ = p.Bridge.SendApp("runMark", map[string]any{"id": id, "version": version, "range": r, "highlight": highlight})
}

// EndRunMark ends run id's mark with outcome ("ok", "failed" or
// "cancelled") and, when e is placed, underlines the error.
func (p *EditorPane) EndRunMark(id int, outcome string, e *app.RunError) {
	msg := map[string]any{"id": id, "outcome": outcome}
	if e.Placed() {
		msg["error"] = map[string]any{
			"line": e.Line, "column": e.Column, "endLine": e.EndLine, "endColumn": e.EndColumn, "message": e.Message,
		}
	}

	_ = p.Bridge.SendApp("runMarkEnd", msg)
}

func (p *EditorPane) onRunMarkCleared(params json.RawMessage) {
	var c struct {
		ID int `json:"id"`
	}

	if json.Unmarshal(params, &c) == nil && p.opts.OnRunMarkCleared != nil {
		p.opts.OnRunMarkCleared(c.ID)
	}
}

func (p *EditorPane) onRunMarkPlaced(params json.RawMessage) {
	var c struct {
		ID        int `json:"id"`
		Line      int `json:"line"`
		Column    int `json:"column"`
		EndLine   int `json:"endLine"`
		EndColumn int `json:"endColumn"`
	}

	if json.Unmarshal(params, &c) == nil && p.opts.OnRunMarkPlaced != nil {
		p.opts.OnRunMarkPlaced(c.ID, app.RunError{Line: c.Line, Column: c.Column, EndLine: c.EndLine, EndColumn: c.EndColumn})
	}
}

// probeReplies are the page messages that answer a probe: each has its
// channel in EditorPane.probes.
var probeReplies = []string{
	"selftest", "menuProbe", "optionsProbe", "lspProbe", "completionProbe", "tableCompletionProbe",
	"runMarkProbe", "undoProbe", "keyProbe", "catalogSearchDone", "dropProbe", "referenceProbe",
	"syncProbe", "focusRuleProbe", "alignProbe", "composeProbe",
}

// newProbes makes the probe table: one channel per reply, room for one
// report each.
func newProbes() map[string]chan json.RawMessage {
	m := make(map[string]chan json.RawMessage, len(probeReplies))
	for _, k := range probeReplies {
		m[k] = make(chan json.RawMessage, 1)
	}

	return m
}

// reply is the channel of the page message key. A key not in
// probeReplies is a programming error.
func (p *EditorPane) reply(key string) chan json.RawMessage {
	ch, ok := p.probes[key]
	if !ok {
		panic("ui: no editor probe answers " + key)
	}

	return ch
}

// deliverProbe hands a probe's report to its waiter, if one is waiting
// (the channel holds one report).
func deliverProbe(ch chan json.RawMessage, params json.RawMessage) {
	select {
	case ch <- params:
	default:
	}
}

// ProbeUndo makes three undoable edits, waits for the app's traffic and
// undoes twice, reporting the text at each step (smoke checks). Call from
// a worker goroutine.
func (p *EditorPane) ProbeUndo(timeout time.Duration) (json.RawMessage, error) {
	return p.probe("undoProbe", nil, timeout)
}

// ProbeKeys reports how many ⌘Z key presses reached the page and whether
// Monaco and the page have the focus (smoke checks). Call from a worker
// goroutine.
func (p *EditorPane) ProbeKeys(timeout time.Duration) (json.RawMessage, error) {
	return p.probe("keyProbe", nil, timeout)
}

// ProbeSync makes one kind of edit in the page (do: type, multi, paste,
// format, undo, redo, crlf, or "" to only read) and reports the page's
// text and model version after it (smoke checks). Call from a worker
// goroutine.
func (p *EditorPane) ProbeSync(do, text string, timeout time.Duration) (json.RawMessage, error) {
	return p.probe("syncProbe", map[string]string{"do": do, "text": text}, timeout)
}

// ProbeFocusRule runs the page's focus rule with a selection outside the
// editor and without one, and reports whether the selection was kept and
// whether Monaco took the focus in the control (smoke checks). Call from
// a worker goroutine.
func (p *EditorPane) ProbeFocusRule(timeout time.Duration) (json.RawMessage, error) {
	return p.probe("focusRuleProbe", nil, timeout)
}

// ProbeDrop drops each text on the page after "FROM " in a fixed query,
// as plain text the way a drag from the explorer arrives ("" drops no
// text, like a file), with the drop limit lowered to maxChars, and
// reports what each drop made (tests). Call from a worker goroutine.
func (p *EditorPane) ProbeDrop(maxChars int, texts []string, timeout time.Duration) (json.RawMessage, error) {
	return p.probe("dropProbe", map[string]any{"max": maxChars, "drops": texts}, timeout)
}

// ReferenceCase is one InsertReference run of ProbeReferences: the text,
// the selection (1-based, as Monaco counts; an end of 0 is the start), and
// the object.
type ReferenceCase struct {
	Text                             string
	Line, Column, EndLine, EndColumn int
	ID                               string
	Table                            bool
}

// ProbeReferences runs InsertReference's edit on each case and returns the
// page's report of the text and cursor after each (tests).
func (p *EditorPane) ProbeReferences(cases []ReferenceCase, timeout time.Duration) (json.RawMessage, error) {
	items := make([]map[string]any, len(cases))
	for i, c := range cases {
		items[i] = map[string]any{
			"text": c.Text, "line": c.Line, "column": c.Column, "endLine": c.EndLine, "endColumn": c.EndColumn,
			"id": c.ID, "table": c.Table,
		}
	}

	return p.probe("referenceProbe", map[string]any{"cases": items}, timeout)
}

// probe sends an app message with params and waits for the page's
// report on ch.
func (p *EditorPane) probe(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	ch := p.reply(method)
	p.opts.Post(func() { _ = p.Bridge.SendApp(method, params) })

	select {
	case r := <-ch:
		return r, nil
	case <-time.After(timeout):
		return nil, errors.New("editor " + method + " timed out")
	}
}

// ProbeCatalogSearchDone tells the page a live catalog search for the open
// document finished with hits, as the bridge does for bqpls/catalogSearch,
// and reports what the page did: {"asked": bool, "why": string}. Call from
// a worker goroutine.
func (p *EditorPane) ProbeCatalogSearchDone(timeout time.Duration) (json.RawMessage, error) {
	select { // a reply to the bridge's own notice is not this probe's
	case <-p.reply("catalogSearchDone"):
	default:
	}

	return p.probe("catalogSearchDone", map[string]string{"uri": p.ActiveURI()}, timeout)
}

// Edit runs an Edit menu command ("undo" or "redo") in the page.
func (p *EditorPane) Edit(cmd string) { _ = p.Bridge.SendApp("edit", map[string]string{"cmd": cmd}) }

// TintStatement tints lines line to endLine (1-based), the statement the
// job tree picked; another tint, ClearStatementTint or another document
// clears it.
func (p *EditorPane) TintStatement(line, endLine int) {
	p.lastTint = [2]int{line, endLine}
	_ = p.Bridge.SendApp("statementTint", map[string]int{"line": line, "endLine": endLine})
}

// ClearStatementTint removes the picked statement's tint.
func (p *EditorPane) ClearStatementTint() {
	if p.lastTint == [2]int{} {
		return
	}

	p.lastTint = [2]int{}
	_ = p.Bridge.SendApp("statementTintClear", nil)
}

// LastStatementTint is the tinted statement's first and last line (0, 0:
// none; smoke checks).
func (p *EditorPane) LastStatementTint() (line, endLine int) { return p.lastTint[0], p.lastTint[1] }

// ClearRunMark removes the run's mark and error underline.
func (p *EditorPane) ClearRunMark() { _ = p.Bridge.SendApp("runMarkClear", nil) }

// ProbeRunMark reports the run mark's lines, its classes and the run
// error markers (smoke checks). Call from a worker goroutine.
func (p *EditorPane) ProbeRunMark(timeout time.Duration) (json.RawMessage, error) {
	return p.probe("runMarkProbe", nil, timeout)
}

// SetKeybindings replaces the keybindings.json rules the editor applies
// itself (editor commands, "-editor.x" removals); an empty list removes
// the previous ones.
func (p *EditorPane) SetKeybindings(rules []app.EditorRule) {
	if rules == nil {
		rules = []app.EditorRule{}
	}

	_ = p.Bridge.SendApp("keybindings", map[string]any{"rules": rules})
}

// SetSnippets replaces the user snippets the editor offers in completion.
func (p *EditorPane) SetSnippets(snippets []app.Snippet) {
	if snippets == nil {
		snippets = []app.Snippet{}
	}

	_ = p.Bridge.SendApp("snippets", map[string]any{"snippets": snippets})
}

// ReloadConfig makes bqpls re-resolve the configuration of the open
// document, which another program may have edited (bqpls/reloadConfig).
func (p *EditorPane) ReloadConfig() {
	_ = p.Bridge.Notify("bqpls/reloadConfig", map[string]any{})
}

// SetOptions applies Monaco editor options (nested objects allowed).
func (p *EditorPane) SetOptions(opts map[string]any) {
	_ = p.Bridge.SendApp("setOptions", opts)
}
