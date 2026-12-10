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
func TestCompletionNewWordNoConsoleError(t *testing.T) {
	p := openCompletionProbe(t)

	before, _ := p.Editor.Diagnostics()

	js := `(async function() {
  const ed = monaco.editor.getEditors()[0], m = ed.getModel();
  const rows = () => document.querySelectorAll('.suggest-widget.visible .monaco-list-row').length;
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  async function listAfter(text) {
    ed.trigger('keyboard', 'type', {text});
    ed.trigger('keyboard', 'editor.action.triggerSuggest', {});
    // A window behind the others gets throttled timers: bound the wait
    // by the clock, not by a count of sleeps.
    for (const t0 = Date.now(); !rows() && Date.now() - t0 < 4000;) await sleep(50);
    return rows();
  }
  const out = {};
  try {
  m.setValue('SELECT a FROM d.ord_x WHERE b = 1\n');
  ed.setPosition({lineNumber: 2, column: 1});
  ed.focus();
  out.opened = await listAfter('x');
  ed.trigger('keyboard', 'type', {text: ' AND y'});
  await sleep(1000);
  out.reopened = await listAfter('\nSELECT 1 FROM d.or');
  out.text = m.getValue();
  ed.trigger('keyboard', 'hideSuggestWidget', {});
  } catch (err) { out.err = String(err && err.stack || err); }
  window.webkit.messageHandlers.bqui.postMessage(JSON.stringify({t:'app', m:'keyProbe', p: out}));
})()`

	onMain(t, func() { p.Editor.Web.Eval(js) })

	var r struct {
		Opened   int    `json:"opened"`
		Reopened int    `json:"reopened"`
		Text     string `json:"text"`
		Err      string `json:"err"`
	}

	select {
	case raw := <-p.Editor.keyProbe:
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("probe reply %s: %v", raw, err)
		}
	case <-time.After(time.Minute):
		errs, boot := p.Editor.Diagnostics()
		t.Fatalf("page probe timed out; console errors %q, boot error %q", errs, boot)
	}

	if r.Err != "" {
		t.Fatalf("probe: %s", r.Err)
	}

	if r.Opened == 0 {
		t.Fatal("no list opened on x: the probe did not reach the open-list case")
	}

	if !strings.Contains(r.Text, "\nx AND y\n") {
		t.Errorf("text %q, want line 2 \"x AND y\"", r.Text)
	}

	if r.Reopened == 0 {
		t.Error("no list opened after the new word")
	}

	if after, _ := p.Editor.Diagnostics(); len(after) > len(before) {
		t.Errorf("console errors: %q", after[len(before):])
	}
}
