//go:build darwin

package ui

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
)

// openCompletionProbe opens the shipped page on an empty query, bqls
// listing the tables o_r_d, x_ord_y, ord_x, zzz and sales_3040_daily in
// p.d, and closes it when the test ends.
func openCompletionProbe(t *testing.T) *ProbeWindow {
	t.Helper()

	dir := t.TempDir()
	opts := bqconfig.DefaultLSPOptions()
	opts.DefaultProject = "p"
	opts.CacheDir = filepath.Join(dir, "cache")

	stores := editor.NewSharedStores(nil)
	if err := stores.Prime(opts); err != nil {
		t.Fatal(err)
	}

	table := func(name string) catalog.TableSummary {
		return catalog.TableSummary{Ref: catalog.TableRef{Project: "p", Dataset: "d", Table: name}, Type: catalog.TableTypeTable}
	}
	stores.PutTableList("p", "d", []catalog.TableSummary{table("o_r_d"), table("x_ord_y"), table("ord_x"), table("zzz"), table("sales_3040_daily")})

	var p *ProbeWindow

	onMain(t, func() {
		ed, err := NewEditorPane(EditorOptions{LSP: opts, Stores: stores, Post: func(fn func()) { objc.Main(fn) }})
		if err != nil {
			t.Error(err)

			return
		}

		ed.SetDocument(Document{Key: "q", Path: filepath.Join(dir, "q.sql"), Text: ""})
		p = openProbe(ed, appkit.MakeRect(0, 0, 900, 700))
	})

	if p == nil {
		t.FailNow()
	}

	t.Cleanup(func() { onMain(t, func() { objc.WithPool(func() { _ = p.Close() }) }) })

	if !p.Editor.WaitReady(editorTestTimeout) {
		t.Fatal("editor not ready")
	}

	return p
}

// TestCompletionMatchTiers types a table name into the shipped page and
// reads the suggestion list: [ui.completion] match ranks prefix matches
// first, then substrings, then scattered characters, whatever Monaco's own
// score prefers (o_r_d hits three word starts), and drops the modes left
// out. A table matching no mode never shows.
func TestCompletionMatchTiers(t *testing.T) {
	p := openCompletionProbe(t)

	shownAfter := func(match []string, prefix, typed string) []string {
		t.Helper()

		onMain(t, func() { p.Editor.SetOptions(map[string]any{"bquiCompletion": map[string]any{"match": match}}) })

		raw, err := p.Editor.ProbeTableCompletion(prefix, []string{typed}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}

		var r struct {
			Steps []struct {
				Labels []string `json:"labels"`
			} `json:"steps"`
		}

		if err := json.Unmarshal(raw, &r); err != nil || len(r.Steps) != 1 {
			t.Fatalf("probe reply %s: %v", raw, err)
		}

		var out []string

		for _, l := range r.Steps[0].Labels {
			name, _, _ := strings.Cut(l, ",")
			out = append(out, name)
		}

		return out
	}
	shown := func(match []string) []string { return shownAfter(match, "SELECT 1 FROM d.", "ord") }

	// Monaco opens no list for a word that reads as a number; in a table
	// path the page asks for one, elsewhere a number stays a number.
	all := []string{"prefix", "substring", "fuzzy"}
	if got := shownAfter(all, "SELECT 1 FROM d.", "3040"); !slices.Equal(got, []string{"sales_3040_daily"}) {
		t.Errorf("FROM d.3040: list %q, want [sales_3040_daily]", got)
	}

	if got := shownAfter(all, "SELECT 1 FROM d.ord_x LIMIT ", "30"); len(got) != 0 {
		t.Errorf("LIMIT 30: list %q, want none", got)
	}

	for _, tc := range []struct {
		match []string
		want  []string
	}{
		{[]string{"prefix", "substring", "fuzzy"}, []string{"ord_x", "x_ord_y", "o_r_d"}},
		{[]string{"fuzzy", "prefix"}, []string{"ord_x", "x_ord_y", "o_r_d"}}, // every name is fuzzy: the server's order
		{[]string{"substring"}, []string{"ord_x", "x_ord_y"}},
		{[]string{"prefix"}, []string{"ord_x"}},
	} {
		got := shown(tc.match)
		if tc.match[0] == "fuzzy" {
			slices.Sort(got)
			slices.Sort(tc.want)
		}

		if !slices.Equal(got, tc.want) {
			t.Errorf("match %v: list %q, want %q", tc.match, got, tc.want)
		}
	}
}

// TestCompletionNewWordNoConsoleError opens the list on a typed word, then
// types text that starts a new word in one edit (" AND y", as the smoke's
// editor-sync flow and a paste-like keystroke do). Monaco's suggest model
// re-entered its refilter there and threw on the completion model the
// inner call dropped; the page must log no console error, and a list must
// still open afterwards.
//
// Go drives each step and polls the page by the clock: the probe window
// sits behind the others, where WebKit throttles the page's timers to
// about one tick a second, so a wait counted in page timers is unreliable.
// A list counts as open when Monaco's completion model holds items and
// the widget shows rows (the widget keeps the rows of a list that became
// empty under its "No suggestions." message).
func TestCompletionNewWordNoConsoleError(t *testing.T) {
	p := openCompletionProbe(t)

	before, _ := p.Editor.Diagnostics()

	// Align on type answers from Go and re-indents the new line after
	// the list was asked for, and Monaco closes a list whose line's
	// indentation changed; when that answer lands depends on the page's
	// timers (later behind other windows), so it is off here.
	onMain(t, func() { p.Editor.SetOptions(map[string]any{"bquiAlignOnType": false}) })

	type status struct {
		State int    `json:"state"`
		Items int    `json:"items"`
		Rows  int    `json:"rows"`
		Text  string `json:"text"`
	}

	// step runs body in the page, then reads the suggest model's status.
	step := func(body string) status {
		t.Helper()

		js := `(function() {
  const ed = monaco.editor.getEditors()[0], m = ed.getModel();
  const sm = ed.getContribution('editor.contrib.suggestController').model;
  let out;
  try {
    ` + body + `;
    const cm = sm._completionModel;
    out = {state: sm.state, items: cm ? cm.items.length : -1, text: m.getValue(),
      rows: document.querySelectorAll('.suggest-widget.visible .monaco-list-row').length};
  } catch (err) { out = {err: String(err && err.stack || err)}; }
  window.webkit.messageHandlers.bqui.postMessage(JSON.stringify({t:'app', m:'keyProbe', p: out}));
})()`

		onMain(t, func() { p.Editor.Web.Eval(js) })

		var st struct {
			status
			Err string `json:"err"`
		}

		select {
		case raw := <-p.Editor.reply("keyProbe"):
			if err := json.Unmarshal(raw, &st); err != nil {
				t.Fatalf("probe reply %s: %v", raw, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("page probe timed out")
		}

		if st.Err != "" {
			t.Fatalf("probe: %s", st.Err)
		}

		return st.status
	}

	// waitList polls until the list shows items, for at most 30 s.
	waitList := func(what string) {
		t.Helper()

		var st status

		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if st = step(""); st.Items > 0 && st.Rows > 0 {
				return
			}
		}

		errs, _ := p.Editor.Diagnostics()
		t.Fatalf("%s: no list within 30 s (last %+v; console errors %q)", what, st, errs[len(before):])
	}

	step(`m.setValue('SELECT a FROM d.ord_x WHERE b = 1\n');
    ed.setPosition({lineNumber: 2, column: 1});
    ed.focus();
    ed.trigger('keyboard', 'type', {text: 'x'});
    ed.trigger('keyboard', 'editor.action.triggerSuggest', {})`)
	waitList("list on x (the case under test needs it open)")

	if st := step(`ed.trigger('keyboard', 'type', {text: ' AND y'})`); !strings.HasSuffix(st.Text, "\nx AND y") {
		t.Errorf("text %q, want line 2 \"x AND y\"", st.Text)
	}

	step(`ed.trigger('keyboard', 'type', {text: '\nSELECT 1 FROM d.or'});
    ed.trigger('keyboard', 'editor.action.triggerSuggest', {})`)
	waitList("list after the new word")
	step(`ed.trigger('keyboard', 'hideSuggestWidget', {})`)

	if after, _ := p.Editor.Diagnostics(); len(after) > len(before) {
		t.Errorf("console errors: %q", after[len(before):])
	}
}
