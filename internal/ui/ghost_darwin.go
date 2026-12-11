package ui

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/complete"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/kiroapi"
)

// ghostSession is shared by every editor in a launch. Only the main thread
// changes the notice, mode, source and active request. The sources run
// off-thread.
type ghostSession struct {
	// complete asks Kiro's autocomplete API (source kiro_api).
	complete func(context.Context, kiroapi.Request, bool) complete.Result
	// agent asks the Compose agent (source compose).
	agent func(context.Context, compose.GhostRequest, bool) compose.GhostResult
	// consent holds the sources the user allowed for this launch.
	consent      map[string]bool
	mode, source string
	// unavailable says why the autocomplete API is off for the launch,
	// agentUnavailable why the Compose agent is blocked until its
	// settings change or Compose is retried.
	unavailable, agentUnavailable string
	temps                         app.TempFinder
	owner                         *Shell
	id                            int
	cancel                        context.CancelFunc
}

// Ghost text's AI sources, the values of [ui.completion] ai_source.
const (
	ghostSourceAgent = "compose"
	ghostSourceAPI   = "kiro_api"
)

// problem is why the source in use cannot answer, "" when it can.
func (g *ghostSession) problem() string {
	if g.source == ghostSourceAPI {
		return g.unavailable
	}

	return g.agentUnavailable
}

func (s *Shell) stopGhost() {
	g := &s.ghost
	if g.owner == s {
		g.cancel()
		g.owner, g.cancel = nil, nil
	}
}

// The first-use notices, one per source, in the status bar's message area.
const (
	ghostNotice      = "Send nearby SQL, the filename and table schemas to AWS (Kiro)? Click to allow for this launch."
	ghostAgentNotice = "Send the SQL around the cursor and table schemas to the Compose agent? " +
		"Each request spends agent credits. Click to allow for this launch."
)

// ghostLimits are the page's context windows, in code points, and how
// long it waits for an answer, per source.
func ghostLimits(source string) (before, after int, timeout time.Duration) {
	if source == ghostSourceAPI {
		return kiroapi.MaxContextChars, kiroapi.MaxContextChars, kiroapi.DefaultTimeout
	}

	return compose.GhostBeforeBytes, compose.GhostAfterBytes, compose.GhostTimeout
}

type ghostRequest struct {
	ID       int          `json:"id"`
	URI      string       `json:"uri"`
	Before   string       `json:"before"`
	After    string       `json:"after"`
	Filename string       `json:"filename"`
	Explicit bool         `json:"explicit"`
	Version  int          `json:"version"`
	Position lsp.Position `json:"position"`
	// Hint names what a ghostHint message reports (ghostHintList,
	// ghostHintPosition, ghostHintClear); Index and Count are the
	// position's suggestion, from 1, and how many there are.
	Hint  string `json:"hint"`
	Index int    `json:"index"`
	Count int    `json:"count"`
}

// The page's ghostHint messages: ⌃\ pressed while the completion list is
// open; the AI suggestion showing after ⌃\ and its count; and the end of
// that suggestion (accepted, dismissed or typed away).
const (
	ghostHintList     = "list"
	ghostHintPosition = "position"
	ghostHintClear    = "clear"
)

// ghostItem is one suggestion in a ghostAI reply; ⌃\ rotates through
// them in order.
type ghostItem struct {
	Text     string   `json:"text"`
	Licenses []string `json:"licenses,omitempty"`
}

func (p *EditorPane) receiveGhost(method string, params json.RawMessage) {
	var q ghostRequest
	// The agent's two context windows, in UTF-8 with JSON escaping.
	if p.opts.OnGhost != nil && len(params) <= 1<<20 && json.Unmarshal(params, &q) == nil && (q.ID > 0 || method == "ghostHint") {
		p.opts.OnGhost(method, q)
	}
}

func (s *Shell) onGhost(method string, q ghostRequest) {
	g := &s.ghost
	switch method {
	case "ghostCancel":
		if g.id == q.ID {
			s.stopGhost()
		}
		return
	case "ghostHint":
		s.ghostHint(q)
		return
	}
	reply := func(items []ghostItem) {
		_ = s.Editor.Bridge.SendApp("ghostAI", map[string]any{"id": q.ID, "version": q.Version, "items": items})
	}
	before, after, timeout := ghostLimits(g.source)
	available := g.complete != nil && g.unavailable == ""
	if g.source != ghostSourceAPI {
		available = g.agent != nil
	}
	// A code point takes at most four UTF-8 bytes.
	if !available || !g.enabled(q.Explicit) ||
		len(q.Before) > 4*before || len(q.After) > 4*after || len(q.URI) > 16<<10 ||
		q.URI != s.Editor.ActiveURI() {
		if q.Explicit && !available {
			s.warn("Ghost text: " + cmp.Or(g.problem(), "the AI source is unavailable"))
		}
		reply(nil)
		return
	}
	if !g.consent[g.source] {
		s.showGhostNotice()
		reply(nil)
		return
	}
	if g.owner != nil {
		g.owner.stopGhost()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	g.owner, g.id, g.cancel = s, q.ID, cancel
	finish := func(answer []ghostItem) {
		if g.owner != s || g.id != q.ID {
			return
		}
		g.owner, g.cancel = nil, nil
		reply(answer)
	}
	if g.source == ghostSourceAPI {
		go s.askGhostAPI(ctx, cancel, q, finish)
	} else {
		go s.askGhostAgent(ctx, cancel, q, finish)
	}
}

// askGhostAgent asks the Compose agent off the main thread and hands the
// answer to finish on it. An explicit request asks for alternatives. A
// blocking failure shows in the Ghost Text submenu, and in the status bar
// too after an explicit request, as any other failure does.
func (s *Shell) askGhostAgent(ctx context.Context, cancel context.CancelFunc, q ghostRequest, finish func([]ghostItem)) {
	defer cancel()
	g := &s.ghost
	tables, temps := s.Editor.ghostContext(ctx, q, &g.temps)
	r := compose.GhostRequest{Before: q.Before, After: q.After, Tables: tables, Temps: temps}
	if q.Explicit {
		r.Alternatives = compose.GhostAlternatives
	}
	res := g.agent(ctx, r, q.Explicit)
	s.main(func() {
		blocked := ""
		if res.Blocked {
			blocked = res.Problem
		}
		if blocked != g.agentUnavailable {
			g.agentUnavailable = blocked
			s.refreshGhostMenus()
		}
		if q.Explicit && g.owner == s && g.id == q.ID {
			s.explainGhost(len(res.Texts) > 0, res.Problem)
		}
		items := make([]ghostItem, len(res.Texts))
		for i, text := range res.Texts {
			items[i] = ghostItem{Text: text}
		}
		finish(items)
	})
}

// askGhostAPI asks Kiro's autocomplete API off the main thread and hands
// the answer to finish on it: every suggestion the service returned, which
// ⌃\ rotates through.
func (s *Shell) askGhostAPI(ctx context.Context, cancel context.CancelFunc, q ghostRequest, finish func([]ghostItem)) {
	defer cancel()
	g := &s.ghost
	req := kiroapi.Request{Before: q.Before, After: q.After, Filename: filepath.Base(q.Filename), Language: "sql", Tables: s.Editor.ghostTables(ctx, q)}
	res := g.complete(ctx, req, q.Explicit)
	s.main(func() {
		if res.Blocked {
			g.unavailable = res.Problem
			s.refreshGhostMenus()
		}
		if q.Explicit && g.owner == s && g.id == q.ID {
			s.explainGhost(len(res.Suggestions) > 0, res.Problem)
		}
		items := make([]ghostItem, len(res.Suggestions))
		for i, a := range res.Suggestions {
			items[i] = ghostItem{Text: a.Text, Licenses: a.Licenses}
		}
		finish(items)
	})
}

// explainGhost says why an explicit request (⌃\) shows nothing, so an
// ask never ends in silence: the source's problem, or no suggestion.
func (s *Shell) explainGhost(shown bool, problem string) {
	switch {
	case problem != "":
		s.warn("Ghost text: " + problem)
	case !shown:
		s.status(ghostNoneText)
	}
}

// ghostNoneText answers an explicit request with no suggestion.
const ghostNoneText = "Ghost text: no suggestions."

// ghostPositionText is the status line for the AI suggestion showing:
// index, from 1, of count.
func ghostPositionText(index, count int) string {
	return "Ghost text: suggestion " + strconv.Itoa(index) + "/" + strconv.Itoa(count)
}

// ghostHint shows what the page reports: the completion list blocks ⌃\,
// or which suggestion shows. The position line goes once its suggestion
// does, unless another message replaced it.
func (s *Shell) ghostHint(q ghostRequest) {
	switch q.Hint {
	case ghostHintList:
		s.status(ghostListText(s.keys.keymap))
	case ghostHintPosition:
		// A sane position only: an answer holds at most a few.
		if q.Index < 1 || q.Index > q.Count || q.Count > 16 {
			return
		}
		s.ghostShown = ghostPositionText(q.Index, q.Count)
		s.status(s.ghostShown)
	case ghostHintClear:
		if s.ghostShown != "" && s.Bar != nil {
			s.Bar.Retract(s.ghostShown)
		}
		s.ghostShown = ""
	}
}

// ghostListText asks to close the completion list first, naming the
// current key for Ask for AI Completion.
func ghostListText(km app.Keymap) string {
	key := "Ask for AI Completion"
	if sc, ok := km.MenuShortcut("bqui.askGhostText"); ok {
		key = sc.Symbols()
	}

	return "Ghost text: press Esc to close the suggestion list, then " + key + "."
}

// For a multi-statement document prioritize the tables at the cursor, so
// an earlier statement cannot fill the provider's whole schema budget.
func (p *EditorPane) ghostTables(ctx context.Context, q ghostRequest) string {
	host := composeHost{p: p}
	res, err := host.DocumentTables(ctx, q.URI, nil)
	if err != nil || len(res.Tables) == 0 {
		return ""
	}
	statement := res.Tables[0].Statement
	for _, table := range res.Tables[1:] {
		if table.Statement != statement {
			statements, _ := host.Statements(ctx, q.URI)
			statement = editor.StatementIndexAt(statements, q.Position.Line, q.Position.Character)
			break
		}
	}
	return compose.RenderTables(res, statement, nil)
}

// ghostContext is the agent's table block, with the cursor statement's
// tables first, and the CREATE TEMP TABLE statements that statement needs
// from outside the text sent.
func (p *EditorPane) ghostContext(ctx context.Context, q ghostRequest, finder *app.TempFinder) (tables, temps string) {
	host := composeHost{p: p}
	stmts, _ := host.Statements(ctx, q.URI)
	at := editor.StatementIndexAt(stmts, q.Position.Line, q.Position.Character)

	if res, err := host.DocumentTables(ctx, q.URI, nil); err == nil && len(res.Tables)+len(res.Extra) > 0 {
		tables = compose.RenderTables(res, at, nil)
	}

	if at < 0 {
		return tables, ""
	}

	doc := finder.Temps(stmts)
	creates := make([]compose.TempCreate, 0, len(doc.Tables))

	for _, t := range doc.Tables {
		creates = append(creates, compose.TempCreate{Name: t.Name, Statements: t.Statements})
	}

	return tables, compose.GhostTemps(stmts, creates, q.Position, q.Before)
}

func (g *ghostSession) enabled(explicit bool) bool {
	return g.mode == "automatic" || (g.mode == "on_request" && explicit)
}

func (s *Shell) showGhostNotice() {
	source, notice := s.ghost.source, ghostNotice
	if source != ghostSourceAPI {
		notice = ghostAgentNotice
	}
	if s.Bar.Message().Text == notice {
		return
	}
	s.Bar.PostAction(app.NewStatus(app.StatusProgress, notice), func() {
		if s.ghost.consent == nil {
			s.ghost.consent = map[string]bool{}
		}
		s.ghost.consent[source] = true
		for _, w := range s.windows {
			w.Bar.Retract(notice)
		}
		s.status("AI ghost text enabled for this launch.")
	})
}

func (s *Shell) applyGhostOptions(opts map[string]any) {
	if completion, ok := opts["bquiCompletion"].(map[string]any); ok {
		mode, _ := completion["ai"].(string)
		source, _ := completion["ai_source"].(string)
		if (mode != s.ghost.mode || source != s.ghost.source) && s.ghost.owner != nil {
			s.ghost.owner.stopGhost()
		}
		s.ghost.mode, s.ghost.source = mode, source
		// The page reads its windows and wait from Go's bounds.
		before, after, timeout := ghostLimits(source)
		completion["before"], completion["after"], completion["timeout"] = before, after, timeout.Milliseconds()
		s.refreshGhostMenus()
	}
}

// setGhostKey writes one [ui.completion] key, ai or ai_source, and
// applies the user file.
func (s *Shell) setGhostKey(key, value string) {
	path := s.opts.Config.UserConfigPath()
	if path == "" {
		s.warn(userFileDisabledText)
		return
	}
	if err := app.SetUserKeys(path, "ui.completion", []app.UserKey{{Name: key, Value: value}}); err != nil {
		s.fail("Could not set ghost text", err)
		return
	}
	_ = s.opts.Config.Invalidate()
	s.ApplyUserSettings()
}

// ghostMenu is Query ▸ Ghost Text: the modes and sources of the Compose
// pull-down's Ghost Text submenu, from the same list.
func (s *Shell) ghostMenu() appkit.MenuItem {
	items := []appkit.MenuItem{
		{Title: "Ask for AI Completion", Symbol: "text.cursor", ID: "bqui.askGhostText", Run: s.askGhostText, Enabled: s.EditorFocused},
		{},
	}

	for _, it := range compose.GhostMenu("", "", "").Items {
		switch {
		case it.Separator:
			items = append(items, appkit.MenuItem{})
		case it.Action == compose.MenuGhostMode:
			items = append(items, appkit.MenuItem{
				Title: it.Title, Run: func() { s.setGhostKey("ai", it.Value) }, Checked: func() bool { return s.ghost.mode == it.Value },
			})
		case it.Action == compose.MenuGhostSource:
			items = append(items, appkit.MenuItem{
				Title: it.Title, Run: func() { s.setGhostKey("ai_source", it.Value) }, Checked: func() bool { return s.ghost.source == it.Value },
			})
		default: // a header: disabled text
			items = append(items, appkit.MenuItem{Title: it.Title, Disabled: true})
		}
	}

	return appkit.MenuItem{Title: "Ghost Text", Symbol: "sparkles", Submenu: &appkit.Menu{Title: "Ghost Text", Items: items}}
}

// ghostOffText answers Ask for AI Completion while ghost text is off.
const ghostOffText = "Ghost text is off: choose On Request or Automatic in Query ▸ Ghost Text."

// askGhostText asks the AI source for ghost text at the editor's cursor,
// or says why it cannot while AI ghost text is off.
func (s *Shell) askGhostText() {
	if s.ghost.mode == "" || s.ghost.mode == compose.GhostOff {
		s.warn(ghostOffText)
		return
	}

	s.Editor.AskGhostText()
}

// refreshGhostMenus rebuilds every window's Compose pull-down, whose
// Ghost Text submenu shows the mode and why AI ghost text is unavailable.
func (s *Shell) refreshGhostMenus() {
	for _, w := range s.windows {
		w.refreshComposeSegment()
	}
}
