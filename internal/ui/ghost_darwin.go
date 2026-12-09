package ui

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/kiroapi"
)

// ghostSession is shared by every editor in a launch. Only the main thread
// changes the notice, mode and active request. The service runs off-thread.
type ghostSession struct {
	complete          func(context.Context, kiroapi.Request, bool) (kiroapi.Suggestion, string)
	consent           bool
	mode, unavailable string
	owner             *Shell
	id                int
	cancel            context.CancelFunc
}

func (s *Shell) stopGhost() {
	g := &s.ghost
	if g.owner == s {
		g.cancel()
		g.owner, g.cancel = nil, nil
	}
}

const ghostNotice = "Send nearby SQL, the filename and table schemas to AWS (Kiro)? Click to allow for this launch."

type ghostRequest struct {
	ID       int          `json:"id"`
	URI      string       `json:"uri"`
	Before   string       `json:"before"`
	After    string       `json:"after"`
	Filename string       `json:"filename"`
	Explicit bool         `json:"explicit"`
	Version  int          `json:"version"`
	Position lsp.Position `json:"position"`
}

func (p *EditorPane) receiveGhost(method string, params json.RawMessage) {
	var q ghostRequest
	// Two UTF-8 context windows, including JSON escaping.
	if p.opts.OnGhost != nil && len(params) <= 256<<10 && json.Unmarshal(params, &q) == nil && q.ID > 0 {
		p.opts.OnGhost(method, q)
	}
}

func (s *Shell) onGhost(method string, q ghostRequest) {
	g := &s.ghost
	if method == "ghostCancel" {
		if g.id == q.ID {
			s.stopGhost()
		}
		return
	}
	reply := func(a kiroapi.Suggestion) {
		_ = s.Editor.Bridge.SendApp("ghostAI", map[string]any{"id": q.ID, "version": q.Version, "text": a.Text, "licenses": a.Licenses})
	}
	if g.complete == nil || g.unavailable != "" || !g.enabled(q.Explicit) ||
		len(q.Before) > 4*kiroapi.MaxContextChars || len(q.After) > 4*kiroapi.MaxContextChars || len(q.URI) > 16<<10 ||
		q.URI != s.Editor.ActiveURI() {
		reply(kiroapi.Suggestion{})
		return
	}
	if !g.consent {
		s.showGhostNotice()
		reply(kiroapi.Suggestion{})
		return
	}
	if g.owner != nil {
		g.owner.stopGhost()
	}
	ctx, cancel := context.WithTimeout(context.Background(), kiroapi.DefaultTimeout)
	g.owner, g.id, g.cancel = s, q.ID, cancel
	complete := g.complete
	go func() {
		defer cancel()
		req := kiroapi.Request{Before: q.Before, After: q.After, Filename: filepath.Base(q.Filename), Language: "sql", Tables: s.Editor.ghostTables(ctx, q)}
		answer, reason := complete(ctx, req, q.Explicit)
		s.main(func() {
			if reason != "" {
				g.unavailable = reason
				s.refreshGhostMenus()
			}
			if g.owner != s || g.id != q.ID {
				return
			}
			g.owner, g.cancel = nil, nil
			reply(answer)
		})
	}()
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

func (g *ghostSession) enabled(explicit bool) bool {
	return g.mode == "automatic" || (g.mode == "on_request" && explicit)
}

func (s *Shell) showGhostNotice() {
	if s.Bar.Message().Text == ghostNotice {
		return
	}
	s.Bar.PostAction(app.NewStatus(app.StatusProgress, ghostNotice), func() {
		s.ghost.consent = true
		for _, w := range s.windows {
			w.Bar.Retract(ghostNotice)
		}
		s.status("AI completion enabled for this launch.")
	})
}

func (s *Shell) applyGhostOptions(opts map[string]any) {
	if completion, ok := opts["bquiCompletion"].(map[string]any); ok {
		mode, _ := completion["ai"].(string)
		if mode != s.ghost.mode && s.ghost.owner != nil {
			s.ghost.owner.stopGhost()
		}
		s.ghost.mode = mode
		s.refreshGhostMenus()
	}
}

func (s *Shell) setGhostMode(mode string) {
	path := s.opts.Config.UserConfigPath()
	if path == "" {
		s.warn(userFileDisabledText)
		return
	}
	if err := app.SetUserKeys(path, "ui.completion", []app.UserKey{{Name: "ai", Value: mode}}); err != nil {
		s.fail("Could not set AI completion mode", err)
		return
	}
	_ = s.opts.Config.Invalidate()
	s.ApplyUserSettings()
}

// ghostMenu is Query ▸ Ghost Text: the AI modes of the Compose
// pull-down's Ghost Text submenu, from the same list.
func (s *Shell) ghostMenu() appkit.MenuItem {
	var items []appkit.MenuItem

	for _, it := range compose.GhostMenu("", "").Items {
		if it.Action == compose.MenuGhostMode {
			items = append(items, appkit.MenuItem{
				Title: it.Title, Run: func() { s.setGhostMode(it.Value) }, Checked: func() bool { return s.ghost.mode == it.Value },
			})
		}
	}

	return appkit.MenuItem{Title: "Ghost Text", Symbol: "sparkles", Submenu: &appkit.Menu{Title: "Ghost Text", Items: items}}
}

// refreshGhostMenus rebuilds every window's Compose pull-down, whose
// Ghost Text submenu shows the mode and why AI ghost text is unavailable.
func (s *Shell) refreshGhostMenus() {
	for _, w := range s.windows {
		w.refreshComposeSegment()
	}
}
