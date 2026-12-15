//go:build darwin

package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

func TestAutocompleteColumnsAndCasing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	cfgTOML := "[format]\nidentifier_style = \"LOWER_CASE\"\nkeyword_style = \"UPPER_CASE\"\n"

	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, "")
	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Editor.Focus()
	})

	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}

	seedUpperTable := func(tableName string, cols ...string) {
		schema := make([]catalog.ColumnMeta, 0, len(cols))
		for _, c := range cols {
			schema = append(schema, catalog.ColumnMeta{Name: c, Type: "STRING"})
		}

		cs, rel := s.stores.AcquireCurrent()
		defer rel()

		cs.PutTable(&catalog.TableMeta{
			Ref:    catalog.TableRef{Project: "bqui-test", Dataset: "my_ds", Table: tableName},
			Type:   catalog.TableTypeTable,
			Schema: schema,
		})
	}

	seedUpperTable("UPPER_TBL", "ORDER_ID", "CUSTOMER_NAME", "CREATED_DATE", "USER")

	eval := ghostPage(t, s)

	pressCtrlSpace := func() {
		onMain(t, func() {
			evDown := systemKey(t, 49, appkit.ModControl, true)
			if !objc.Send[bool](s.Window, "performKeyEquivalent:", evDown) {
				objc.Msg(s.Window, "sendEvent:", evDown)
				objc.Msg(s.Window, "sendEvent:", systemKey(t, 49, appkit.ModControl, false))
			}
		})
	}

	topCompletionLabels := func() []string {
		raw := eval(`
			const sm = ed.getContribution('editor.contrib.suggestController').model;
			const cm = sm && sm._completionModel;
			if (!cm || sm.state === 0) return '[]';
			return JSON.stringify(cm.items.slice(0, 12).map(i => {
				const l = i.completion.label;
				return typeof l === 'string' ? l : (l && l.label) || '';
			}));
		`)

		var out []string
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("unmarshal completion labels %q: %v", raw, err)
		}

		return out
	}

	triggerAndWaitColumns := func(desc string, want ...string) {
		t.Helper()

		pressCtrlSpace()

		var got []string

		ok := waitFor(5*time.Second, func() bool {
			got = topCompletionLabels()
			for _, w := range want {
				if !slices.Contains(got, w) {
					return false
				}
			}

			return true
		})
		if !ok {
			t.Fatalf("%s: expected %v in top completions, got %v", desc, want, got)
		}

		for _, item := range got {
			for _, upper := range []string{"ORDER_ID", "CUSTOMER_NAME", "CREATED_DATE", "ALPHA_COL"} {
				if item == upper {
					t.Fatalf("%s: offered upper-case column %q despite identifier_style = LOWER_CASE (top=%v)", desc, item, got)
				}
			}
		}
	}

	// 1. Direct WHERE completion with UPPER_TBL offers columns in lower_case.
	//nolint:unqueryvet // exact user repro SQL for editor completion
	eval(`
		ed.trigger('test', 'hideSuggestWidget', {});
		m.setValue('SELECT *\n  FROM my_ds.UPPER_TBL\nWHERE ');
		ed.setPosition({ lineNumber: 3, column: 7 });
	`)
	triggerAndWaitColumns("WHERE with exact table case", "created_date", "customer_name", "order_id")

	// 2. Formatting with LOWER_CASE rewrites FROM my_ds.UPPER_TBL -> my_ds.upper_tbl;
	// both WHERE | and SELECT | must still resolve UPPER_TBL and offer lower_case columns.
	//nolint:unqueryvet // exact user repro SQL for editor completion
	eval(`
		ed.trigger('test', 'hideSuggestWidget', {});
		m.setValue('SELECT *\n  FROM my_ds.UPPER_TBL');
		await ed.getAction('editor.action.formatDocument').run();
	`)

	formatted := eval(`return m.getValue();`)
	if !strings.Contains(formatted, "my_ds.upper_tbl") {
		t.Fatalf("expected bqfmt LOWER_CASE to lowercase table ref, got:\n%s", formatted)
	}

	eval(`
		const last = m.getLineCount();
		ed.setPosition({ lineNumber: last, column: m.getLineMaxColumn(last) });
		ed.trigger('keyboard', 'type', { text: '\nWHERE ' });
	`)
	triggerAndWaitColumns("WHERE after bqfmt lowercased table name", "created_date", "customer_name", "order_id")

	eval(`
		ed.trigger('test', 'hideSuggestWidget', {});
		ed.setPosition({ lineNumber: 1, column: 8 });
	`)
	triggerAndWaitColumns("SELECT after bqfmt lowercased table name", "created_date", "customer_name", "order_id")

	// 3. Triggering Ctrl+Space at SELECT | before FROM exists, then adding FROM on line 2,
	// must invalidate the cached completion list and offer columns immediately.
	eval(`
		ed.trigger('test', 'hideSuggestWidget', {});
		m.setValue('SELECT ');
		ed.setPosition({ lineNumber: 1, column: 8 });
	`)
	pressCtrlSpace()

	if !waitFor(5*time.Second, func() bool { return len(topCompletionLabels()) > 0 }) {
		t.Fatal("initial SELECT completion did not open")
	}

	eval(`
		ed.trigger('test', 'hideSuggestWidget', {});
		ed.trigger('keyboard', 'type', { text: '\n  FROM my_ds.upper_tbl' });
		ed.setPosition({ lineNumber: 1, column: 8 });
	`)
	triggerAndWaitColumns("SELECT after adding FROM on line 2", "created_date", "customer_name", "order_id")

	// 4. Scratch inmemory:// document (no file path, as in ProbeWindow or a scratch
	// workspace) honors user config LOWER_CASE too.
	var probe *ProbeWindow

	onMain(t, func() {
		var err error

		probe, err = s.OpenProbeWindow()
		if err != nil {
			t.Fatal(err)
		}
	})
	defer onMain(t, func() { _ = probe.Close() })

	if !probe.Editor.WaitReady(20 * time.Second) {
		t.Fatal("probe editor not ready")
	}

	probeEval := func(body string) string {
		t.Helper()

		js := `(async function() {
  const ed = monaco.editor.getEditors()[0], m = ed.getModel();
  let value;
  try { value = await (async () => {` + body + `})(); }
  catch (err) { value = String(err); }
  window.webkit.messageHandlers.bqui.postMessage(JSON.stringify({t:'app', m:'keyProbe', p:{value}}));
})()`

		onMain(t, func() { probe.Editor.Web.Eval(js) })

		select {
		case raw := <-probe.Editor.reply("keyProbe"):
			var result struct{ Value string }
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}

			return result.Value
		case <-time.After(8 * time.Second):
			t.Fatal("probe eval timed out")

			return ""
		}
	}

	if uri := probeEval(`return m.uri.toString();`); uri != "file:///bqui/tab-1.sql" {
		t.Fatalf("expected probe editor on scratch tab-1 URI, got %q", uri)
	}

	//nolint:unqueryvet // exact user repro SQL for editor completion
	probeEval(`
		m.setValue('SELECT *\n  FROM my_ds.upper_tbl\nWHERE ');
		ed.setPosition({ lineNumber: 3, column: 7 });
		ed.trigger('test', 'editor.action.triggerSuggest', {});
	`)

	var probeLabels []string

	ok := waitFor(5*time.Second, func() bool {
		raw := probeEval(`
			const sm = ed.getContribution('editor.contrib.suggestController').model;
			const cm = sm && sm._completionModel;
			if (!cm || sm.state === 0) return '[]';
			return JSON.stringify(cm.items.slice(0, 12).map(i => {
				const l = i.completion.label;
				return typeof l === 'string' ? l : (l && l.label) || '';
			}));
		`)
		_ = json.Unmarshal([]byte(raw), &probeLabels)

		return slices.Contains(probeLabels, "created_date") &&
			slices.Contains(probeLabels, "customer_name") &&
			slices.Contains(probeLabels, "order_id")
	})
	if !ok {
		t.Fatalf("WHERE in inmemory:// scratch document: got %v", probeLabels)
	}

	// 5. RefreshChildPath updates GcloudPath on both SharedStores and ConfigureLSP
	// without dropping CacheDir, keeping disk-backed SharedStores listings visible
	// after bqls rotates to the new GcloudPath store.
	fakeBin := t.TempDir()
	fakeGcloud := filepath.Join(fakeBin, "gcloud")

	if err := os.WriteFile(fakeGcloud, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		s.opts.ChildPath = func() string { return fakeBin }
		s.RefreshChildPath()
	})

	cfgAfter := s.Editor.Configured()
	if cfgAfter.GcloudPath != fakeGcloud {
		t.Fatalf("Configured().GcloudPath = %q, want %q", cfgAfter.GcloudPath, fakeGcloud)
	}

	if cfgAfter.CacheDir == "" {
		t.Fatal("Configured().CacheDir should be preserved in fake mode")
	}

	s.stores.PutTableList("bqui-test", "my_ds", []catalog.TableSummary{
		{Ref: catalog.TableRef{Project: "bqui-test", Dataset: "my_ds", Table: "SECOND_TBL"}, Type: catalog.TableTypeTable},
	})

	eval(`
		ed.trigger('test', 'hideSuggestWidget', {});
		m.setValue('SELECT 1\n  FROM my_ds.');
		ed.setPosition({ lineNumber: 2, column: 14 });
	`)
	triggerAndWaitColumns("FROM my_ds. after RefreshChildPath + ConfigureLSP", "SECOND_TBL")

	if errs, boot := s.Editor.Diagnostics(); len(errs) != 0 || boot != "" {
		t.Fatalf("editor diagnostics: %v, %s", errs, boot)
	}
}
