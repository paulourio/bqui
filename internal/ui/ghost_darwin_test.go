package ui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/kiroapi"
	"github.com/paulourio/bqui/internal/objc"
)

// Ghost Text lives in the Compose pull-down, Off by default. A mode chosen
// there is written to [ui.completion] ai, and Query ▸ Ghost Text, built
// from the same list, checks it too.
func TestGhostTextMenu(t *testing.T) {
	s := newReleaseShell(t)

	modes := func() (string, int) {
		_, items := s.ComposeSegmentState()

		var (
			got       []string
			automatic int
		)

		for i, it := range items {
			if it.Action != compose.MenuGhostMode {
				continue
			}

			if it.Value == compose.GhostAutomatic {
				automatic = i + 1
			}

			if it.Checked {
				got = append(got, "✓"+it.Title)
			} else {
				got = append(got, it.Title)
			}
		}

		return strings.Join(got, "|"), automatic
	}

	onMain(t, func() {
		got, automatic := modes()
		if got != "✓Off|On Request|Automatic" {
			t.Fatalf("fresh config: %q", got)
		}

		s.runComposeItem(automatic)

		if got, _ = modes(); got != "Off|On Request|✓Automatic" || s.ghost.mode != compose.GhostAutomatic {
			t.Fatalf("after choosing Automatic: %q, mode %q", got, s.ghost.mode)
		}

		var query []string

		for _, it := range s.ghostMenu().Submenu.Items {
			if it.Checked() {
				query = append(query, "✓"+it.Title)
			} else {
				query = append(query, it.Title)
			}
		}

		if strings.Join(query, "|") != got {
			t.Errorf("Query ▸ Ghost Text %q, pull-down %q", query, got)
		}
	})

	b, err := os.ReadFile(s.opts.Config.UserConfigPath())
	if err != nil || !strings.Contains(string(b), `ai = "automatic"`) {
		t.Fatalf("user file: %v\n%s", err, b)
	}
}

func TestGhostTablesAtCursor(t *testing.T) {
	const first = "demo-project.sample_data.first_table"
	const second = "demo-project.sample_data.second_table"
	const sql = "SELECT amount FROM `" + first + "`;\nSELECT label FROM `" + second + "`"
	s, _, queries := newLibraryShell(t, sql)
	if !s.Editor.WaitReady(20*time.Second) || !waitFor(5*time.Second, func() bool {
		return editor.SamePath(s.Editor.ActiveURI(), queries[0].Path)
	}) {
		t.Fatal("editor did not open the query")
	}
	q := ghostRequest{URI: s.Editor.ActiveURI()}
	onMain(t, func() {
		s.Editor.SetDocument(Document{Key: s.Workspace.DocKey(), Text: sql, Path: queries[0].Path})
		if s.Editor.ActiveURI() != q.URI {
			t.Error("reopening the current model lost its completion URI")
		}
	})
	for line, wantFirst := range []string{first, second} {
		q.Position.Line = line
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		block := s.Editor.ghostTables(ctx, q)
		cancel()
		i, j := strings.Index(block, first), strings.Index(block, second)
		if i < 0 || j < 0 || (i < j) != (wantFirst == first) {
			t.Fatalf("cursor on line %d: expected %s first, got %q", line, wantFirst, block)
		}
	}
}

// Run the shipped Monaco editor, its bqpls transport, and the native AI notice.
// The AI source talks only to the loopback fixture.
func TestGhostEditor(t *testing.T) {
	var calls atomic.Int32
	started, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		before, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(string(before), "-- waiting") {
			started <- struct{}{}
			select {
			case <-r.Context().Done():
				stopped <- struct{}{}
			case <-time.After(3 * time.Second):
			}
			return
		}
		_ = json.NewEncoder(w).Encode(kiroapi.Suggestion{Text: "first word\nsecond line", Licenses: []string{"MIT"}})
	}))
	defer srv.Close()
	s, _, queries := newLibraryShell(t, "SELECT 1", "SELECT 2")
	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}
	onMain(t, func() {
		s.ghost.mode, s.ghost.unavailable = "on_request", ""
		s.ghost.complete = func(ctx context.Context, q kiroapi.Request, _ bool) (kiroapi.Suggestion, string) {
			var out kiroapi.Suggestion
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(q.Before))
			if err != nil {
				return out, err.Error()
			}
			resp, err := srv.Client().Do(r)
			if err != nil {
				return out, err.Error()
			}
			defer resp.Body.Close()
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				return out, err.Error()
			}
			return out, ""
		}
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Editor.Focus()
	})
	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}

	// Execute each phase on the page and return only its result. Dispatch
	// keydown on Monaco's input so its real context-key rules choose the action.
	eval := func(body string) string {
		t.Helper()
		js := `(async function() {
  const ed = monaco.editor.getEditors()[0], m = ed.getModel();
  const visible = () => ed._contextKeyService.getContextKeyValue('inlineSuggestionVisible');
  async function waitFor(check) {
    for (let n = 0; n < 200; n++) {
      if (check()) return;
      await new Promise(resolve => setTimeout(resolve, 20));
    }
    throw Error('timeout: ' + check);
  }
  function reset(text) {
    ed.updateOptions({quickSuggestions: false});
    m.setValue(text);
    ed.setPosition(m.getPositionAt(text.length));
    ed.focus();
  }
  function type(text) { ed.trigger('keyboard', 'type', {text}); }
  function key(key, code, keyCode, modifiers = {}) {
    document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {
      key, code, keyCode, which: keyCode, bubbles: true, cancelable: true, ...modifiers
    }));
  }
  let value;
  try { value = await (async () => {` + body + `})(); }
  catch (err) { value = String(err); }
  window.webkit.messageHandlers.bqui.postMessage(JSON.stringify({t:'app', m:'keyProbe', p:{value}}));
})()`
		onMain(t, func() { s.Editor.Web.Eval(js) })
		select {
		case raw := <-s.Editor.keyProbe:
			var result struct{ Value string }
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			return result.Value
		case <-time.After(8 * time.Second):
			t.Fatal("page probe timed out")
			return ""
		}
	}
	const sql = "SELECT CASE WHEN TRUE THEN 1 ELSE 0 "
	if got := eval(`
		reset('SELECT CASE WHEN TRUE THEN 1 ELSE 0');
		type(' ');
		await waitFor(visible);
		key('Tab','Tab',9);
		return m.getValue()
	`); got != sql+"END" {
		t.Fatalf("local Tab: %q", got)
	}
	if calls.Load() != 0 {
		t.Fatal("local result contacted AI")
	}
	const ask = `key('\\','Backslash',220,{altKey:true});`
	if got := eval(`reset('SELECT ');` + ask + `return 'asked'`); got != "asked" {
		t.Fatal(got)
	}
	if !waitFor(4*time.Second, func() bool {
		var shown bool
		onMain(t, func() { shown = s.Bar.Message().Text == ghostNotice })
		return shown
	}) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		stats, _ := s.Editor.Bridge.PageStats(ctx)
		t.Fatalf("no notice: AI requests %d, active URI %q, editor %s", stats.PostsByKind["app:ghostAI"].N, s.Editor.ActiveURI(), eval(`return JSON.stringify([ed.hasTextFocus(),m.uri.toString(true),ed.getPosition(),ed.getAction('bqui.askInlineCompletion').isSupported()])`))
	}
	if calls.Load() != 0 {
		t.Fatal("sent before consent")
	}
	onMain(t, s.Bar.Click)
	if got := eval(`ed.updateOptions({inlineSuggest:{showToolbar:'always'}});` + ask + `
		await waitFor(visible);
		await waitFor(()=>Array.from(document.querySelectorAll('.warningMessage')).some(n=>n.textContent==='License: MIT'));
		key('ArrowRight','ArrowRight',39,{metaKey:true});
		return m.getValue()
	`); got != "SELECT first" {
		t.Fatalf("AI word: %q", got)
	}
	if got := eval(`
		await waitFor(visible);
		key('ArrowDown','ArrowDown',40,{metaKey:true});
		return m.getValue()
	`); got != "SELECT first word\n" {
		t.Fatalf("AI line: %q", got)
	}
	if got := eval(`
		key('Escape','Escape',27);
		await waitFor(()=>!visible());
		return m.getValue()
	`); got != "SELECT first word\n" {
		t.Fatalf("Escape: %q", got)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("explicit and partial accepts sent %d requests", got)
	}

	// Configure through the same option payload as Settings. A deterministic
	// local hit must still win in automatic mode.
	onMain(t, func() {
		settings, _ := app.EditorOptions(map[string]any{"completion": map[string]any{"ai": "automatic", "ai_delay": "100ms"}})
		s.applyGhostOptions(settings)
		s.Editor.SetOptions(settings)
	})
	if got := eval(`
		reset('SELECT CASE WHEN TRUE THEN 1 ELSE 0');
		type(' ');
		await waitFor(visible);
		key('Tab','Tab',9);
		return m.getValue()
	`); got != sql+"END" || calls.Load() != 1 {
		t.Fatalf("automatic local hit: %q, %d AI calls", got, calls.Load())
	}
	if got := eval(`
		reset('SELECT CASE WHEN TRUE THEN 1 ELSE');
		type(' ');
		await waitFor(visible);
		type('f');
		await waitFor(visible);
		key('Tab','Tab',9);
		return m.getValue()
	`); got != "SELECT CASE WHEN TRUE THEN 1 ELSE first word\nsecond line" || calls.Load() != 2 {
		t.Fatalf("automatic fallback: %q, %d AI calls", got, calls.Load())
	}

	if got := eval(`
		reset('SELECT 1');
		ed.setSelection(new monaco.Selection(1,1,1,9));
		key('Tab','Tab',9);
		return m.getValue()
	`); got != "  SELECT 1" {
		t.Fatalf("Tab with selection: %q", got)
	}
	if got := eval(`
		reset('');
		ed.getContribution('snippetController2').insert('SELECT ${1:one}, ${2:two}');
		key('Tab','Tab',9);
		return m.getValueInRange(ed.getSelection())
	`); got != "two" {
		t.Fatalf("Tab in snippet: %q", got)
	}
	if got := eval(`
		reset('SEL');
		ed.trigger('keyboard','editor.action.triggerSuggest',{});
		await waitFor(()=>ed._contextKeyService.getContextKeyValue('suggestWidgetVisible') && document.querySelector('.suggest-widget .monaco-list-row'));
		key('Tab','Tab',9);
		return m.getValue().trim()
	`); got != "SELECT" {
		t.Fatalf("Tab with list: %q", got)
	}

	if got := eval(`reset('-- waiting');` + ask + `return 'asked'`); got != "asked" {
		t.Fatal(got)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("delayed request did not start")
	}
	onMain(t, func() { s.OpenLibraryQuery(queries[1].Path) })
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("switch did not cancel HTTP request")
	}
	if got := eval(`return JSON.stringify([m.getValue().trim(),!!visible()])`); got != `["SELECT 2",false]` {
		t.Fatalf("after switch: %s", got)
	}
	if errs, boot := s.Editor.Diagnostics(); len(errs) != 0 || boot != "" {
		t.Fatalf("editor diagnostics: %v, %s", errs, boot)
	}
}
