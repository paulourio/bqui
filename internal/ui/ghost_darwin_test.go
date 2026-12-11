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
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/complete"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/kiroapi"
	"github.com/paulourio/bqui/internal/objc"
)

// Ghost Text lives in the Compose pull-down, On Request by default. A mode chosen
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
		if got != "Off|✓On Request|Automatic" {
			t.Fatalf("fresh config: %q", got)
		}

		s.runComposeItem(automatic)

		if got, _ = modes(); got != "Off|On Request|✓Automatic" || s.ghost.mode != compose.GhostAutomatic {
			t.Fatalf("after choosing Automatic: %q, mode %q", got, s.ghost.mode)
		}

		var query []string

		for _, it := range s.ghostMenu().Submenu.Items {
			if it.Checked == nil {
				continue // the source items follow the modes
			}

			if it.Title == "Compose Agent" {
				break
			}

			if it.Checked() {
				query = append(query, "✓"+it.Title)
			} else {
				query = append(query, it.Title)
			}
		}

		if strings.Join(query, "|") != got {
			t.Errorf("Query ▸ Ghost Text %q, pull-down %q", query, got)
		}

		_, items := s.ComposeSegmentState()
		for i, it := range items {
			if it.Action == compose.MenuGhostSource && it.Value == ghostSourceAPI {
				s.runComposeItem(i + 1)
			}
		}

		if s.ghost.source != ghostSourceAPI {
			t.Errorf("source %q after choosing the autocomplete API", s.ghost.source)
		}
	})

	b, err := os.ReadFile(s.opts.Config.UserConfigPath())
	if err != nil || !strings.Contains(string(b), `ai = "automatic"`) || !strings.Contains(string(b), `ai_source = "kiro_api"`) {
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
		// bqpls lists the tables once it has analyzed the document, which
		// takes longer than one request's 2 s on a busy test Mac: ask until
		// both tables appear, then check their order.
		var block string
		waitFor(15*time.Second, func() bool {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			block = s.Editor.ghostTables(ctx, q)

			return strings.Contains(block, first) && strings.Contains(block, second)
		})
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
		settings, _ := app.EditorOptions(map[string]any{"completion": map[string]any{"ai": "on_request", "ai_source": "kiro_api"}})
		s.applyGhostOptions(settings)
		s.Editor.SetOptions(settings)
		s.ghost.unavailable = ""
		s.ghost.complete = func(ctx context.Context, q kiroapi.Request, _ bool) complete.Result {
			var out kiroapi.Suggestion
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(q.Before))
			if err != nil {
				return complete.Result{Problem: err.Error()}
			}
			resp, err := srv.Client().Do(r)
			if err != nil {
				return complete.Result{Problem: err.Error()}
			}
			defer resp.Body.Close()
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				return complete.Result{Problem: err.Error()}
			}
			return complete.Result{Suggestions: []kiroapi.Suggestion{out}}
		}
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Editor.Focus()
	})
	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}

	eval := ghostPage(t, s)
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
	// The first request goes through the bqui.askGhostText command (⌃\),
	// which says so while AI ghost text is off; later ones call what its
	// runAction message calls.
	const ask = `window.bqui.action('bqui.askGhostText');`
	if got := eval(`reset('SELECT '); return 'ready'`); got != "ready" {
		t.Fatal(got)
	}
	onMain(t, func() {
		s.ghost.mode = compose.GhostOff
		if !s.RunCommand("bqui.askGhostText") || s.Bar.Message().Text != ghostOffText {
			t.Errorf("ask while off: status %q, want %q", s.Bar.Message().Text, ghostOffText)
		}
		s.ghost.mode = compose.GhostOnRequest
		if !s.RunCommand("bqui.askGhostText") {
			t.Error("bqui.askGhostText did not run with the editor focused")
		}
	})
	if !waitFor(4*time.Second, func() bool {
		var shown bool
		onMain(t, func() { shown = s.Bar.Message().Text == ghostNotice })
		return shown
	}) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		stats, _ := s.Editor.Bridge.PageStats(ctx)
		t.Fatalf("no notice: AI requests %d, active URI %q, editor %s", stats.PostsByKind["app:ghostAI"].N, s.Editor.ActiveURI(), eval(`return JSON.stringify([ed.hasTextFocus(),m.uri.toString(true),ed.getPosition(),ed.getAction('bqui.askGhostText').isSupported()])`))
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
		settings, _ := app.EditorOptions(map[string]any{"completion": map[string]any{"ai": "automatic", "ai_source": "kiro_api", "ai_delay": "100ms"}})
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

// ghostPage runs each phase of a test on the page and returns only its
// result. It dispatches keydown on Monaco's input so its real
// context-key rules choose the action.
func ghostPage(t *testing.T, s *Shell) func(string) string {
	t.Helper()

	return func(body string) string {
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
}

// TestGhostAgentEditor runs the Compose agent source in the shipped
// editor with a fake agent: the request carries the query, its tables and
// the temp table declared outside the text sent; a multi-line answer
// shows and Tab accepts it; a keystroke cancels the request in flight; an
// answer for an older version never shows; and typing in on-request mode
// asks nothing.
func TestGhostAgentEditor(t *testing.T) {
	const create = "CREATE TEMP TABLE stage AS SELECT 1 AS order_qty;\n"
	filler := strings.Repeat("-- filler line\n", compose.GhostBeforeBytes/15+200)
	sql := create + filler + "SELECT s.\n  FROM stage AS s;\n"

	type call struct {
		r        compose.GhostRequest
		explicit bool
	}

	calls, stopped := make(chan call, 8), make(chan struct{}, 1)
	release := make(chan struct{})

	s, _, _ := newLibraryShell(t, sql)
	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		settings, _ := app.EditorOptions(map[string]any{"completion": map[string]any{"ai": "on_request", "ai_source": "compose"}})
		s.applyGhostOptions(settings)
		s.Editor.SetOptions(settings)
		s.ghost.consent = map[string]bool{ghostSourceAgent: true}
		s.ghost.agent = func(ctx context.Context, r compose.GhostRequest, explicit bool) compose.GhostResult {
			calls <- call{r, explicit}

			switch {
			case strings.HasSuffix(r.Before, "-- waiting"):
				<-ctx.Done()
				stopped <- struct{}{}

				return compose.GhostResult{}
			case strings.HasSuffix(r.Before, "-- stale"):
				<-release // answers although the request was cancelled

				return compose.GhostResult{Texts: []string{" stale answer"}}
			}

			return compose.GhostResult{Texts: []string{"order_qty,\n       s.order_qty * 2 AS double_qty"}}
		}
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Editor.Focus()
	})

	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}

	eval := ghostPage(t, s)

	// What the bqui.askGhostText command's runAction message calls.
	const ask = `window.bqui.action('bqui.askGhostText');`

	if got := eval(`
		ed.updateOptions({quickSuggestions: false});
		ed.setPosition(m.getPositionAt(m.getValue().indexOf('s.\n') + 2));
		ed.focus();` + ask + `
		await waitFor(visible);
		key('Tab','Tab',9);
		return m.getValue().slice(m.getValue().indexOf('SELECT s.'))
	`); got != "SELECT s.order_qty,\n       s.order_qty * 2 AS double_qty\n  FROM stage AS s;\n" {
		t.Fatalf("agent answer: %q", got)
	}

	c := <-calls
	if !c.explicit || !strings.HasSuffix(c.r.Before, "SELECT s.") || c.r.After != "\n  FROM stage AS s;\n" ||
		utf8.RuneCountInString(c.r.Before) != compose.GhostBeforeBytes || strings.Contains(c.r.Before, "CREATE") ||
		c.r.Temps != create {
		t.Fatalf("request: explicit %v, before %d code points ending %q, after %q, temps %q",
			c.explicit, utf8.RuneCountInString(c.r.Before), c.r.Before[max(0, len(c.r.Before)-20):], c.r.After, c.r.Temps)
	}

	// Typing in on-request mode asks nothing.
	if got := eval(`reset('SELECT ');type('a');type('b');await new Promise(r=>setTimeout(r,1500));return m.getValue()`); got != "SELECT ab" {
		t.Fatal(got)
	}

	if len(calls) != 0 {
		t.Fatalf("typing sent %d requests", len(calls))
	}

	// A keystroke cancels the request in flight.
	if got := eval(`reset('-- waiting');` + ask + `return 'asked'`); got != "asked" {
		t.Fatal(got)
	}

	<-calls

	eval(`type('x'); return ''`)

	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("a keystroke did not cancel the request")
	}

	// An answer for an older version never shows.
	if got := eval(`reset('-- stale');` + ask + `return 'asked'`); got != "asked" {
		t.Fatal(got)
	}

	<-calls

	eval(`type('y'); return ''`)
	close(release)

	if got := eval(`await new Promise(r=>setTimeout(r,500));return JSON.stringify([m.getValue(),!!visible()])`); got != `["-- staley",false]` {
		t.Fatalf("after a stale answer: %s", got)
	}

	if errs, boot := s.Editor.Diagnostics(); len(errs) != 0 || boot != "" {
		t.Fatalf("editor diagnostics: %v, %s", errs, boot)
	}
}
