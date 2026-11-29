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

// newCompose starts the Compose service for the shell's editor. Nothing
// runs until the user opens a box.
func (s *Shell) newCompose(dir string, cfg *bqconfig.Loader) {
	s.compose = compose.NewService(compose.ServiceOptions{Dir: composeDir(dir), Logger: slog.Default()})
	s.Editor.compose = compose.NewController(s.compose, composeHost{p: s.Editor, cfg: cfg}, slog.Default())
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

	if set.Agent == compose.AgentOff && old.Agent != compose.AgentOff {
		s.Editor.compose.Disable(composeOffText)
	}

	// The Compose Agent menu lists the configured agents.
	if !slices.Equal(compose.AgentChoices(set), compose.AgentChoices(old)) {
		s.rebuildMenus()
	}

	return warnings
}

// Compose opens the Compose box at the cursor (Query ▸ Compose…).
func (s *Shell) Compose() { s.Editor.Action("bqui.compose") }

// composeEnabled keeps Compose… available unless agent = "off": a missing
// CLI is explained inside the box, which a disabled item cannot do.
func (s *Shell) composeEnabled() bool {
	return s.compose == nil || s.compose.Settings().Agent != compose.AgentOff
}

// StopCompose stops the agent CLIs, at quit.
func (s *Shell) StopCompose() {
	if s.Editor != nil && s.Editor.compose != nil {
		s.Editor.compose.Close()
	}

	if s.compose != nil {
		s.compose.Stop()
	}
}

// ComposeService is the shell's Compose service (smoke checks).
func (s *Shell) ComposeService() *compose.Service { return s.compose }

// onCompose hands a page message to the controller, or a probe report
// to the smoke check waiting for it.
func (p *EditorPane) onCompose(method string, params json.RawMessage) {
	if method == "composeProbe" {
		select {
		case p.composeProbe <- params:
		default:
		}

		return
	}

	if p.compose != nil {
		p.compose.Handle(params)
	}
}

// ProbeCompose drives the Compose box with one action ("open", "send",
// "accept", "discard", "stop", "close", "runKey" or "" to only read it)
// and returns what the page reports (smoke checks). Call from a worker
// goroutine.
func (p *EditorPane) ProbeCompose(do, text string, timeout time.Duration) (json.RawMessage, error) {
	objc.Main(func() {
		_ = p.Bridge.SendApp("composeProbe", map[string]string{"do": do, "text": text})
	})

	select {
	case r := <-p.composeProbe:
		return r, nil
	case <-time.After(timeout):
		return nil, errors.New("compose probe timed out")
	}
}
