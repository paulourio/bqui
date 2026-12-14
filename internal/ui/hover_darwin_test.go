//go:build darwin

package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// TestEditorHover verifies [ui.editor] hover = false turns Monaco's mouse
// hover off while ⌃J (bqui.showHover) still opens and focuses the hover
// popup at the cursor, and restoring hover = true re-enables mouse hover.
func TestEditorHover(t *testing.T) {
	const sql = "WITH t AS (SELECT 1 AS order_count)\nSELECT order_count FROM t"

	s, _, _ := newLibraryShell(t, sql)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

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

	eval := ghostPage(t, s)

	if got := eval(`return ed.getOption(monaco.editor.EditorOption.hover).enabled`); got != "on" {
		t.Fatalf("default Monaco hover.enabled = %q, want on", got)
	}

	onMain(t, func() {
		opts, warnings := app.EditorOptions(map[string]any{"editor": map[string]any{"hover": false}})
		if len(warnings) != 0 {
			t.Fatalf("warnings: %v", warnings)
		}

		s.Editor.SetOptions(opts)
	})

	if got := eval(`
		await waitFor(() => ed.getOption(monaco.editor.EditorOption.hover).enabled === 'off');
		return ed.getOption(monaco.editor.EditorOption.hover).enabled;
	`); got != "off" {
		t.Fatalf("hover=false: Monaco hover.enabled = %q, want off", got)
	}

	// Put the cursor on order_count in SELECT order_count FROM t (line 2, col 10)
	// and verify mouse hover over the same position stays hidden while hover is off.
	if got := eval(`
		ed.setPosition({ lineNumber: 2, column: 10 });
		ed.focus();
		const px = ed.getScrolledVisiblePosition({ lineNumber: 2, column: 10 });
		const rect = ed.getDomNode().getBoundingClientRect();
		const target = document.elementFromPoint(rect.left + px.left + 2, rect.top + px.top + 2) || ed.getDomNode();
		target.dispatchEvent(new MouseEvent('mousemove', {
			clientX: rect.left + px.left + 2, clientY: rect.top + px.top + 2, bubbles: true
		}));
		await new Promise(r => setTimeout(r, 600));
		const h = document.querySelector('.monaco-hover');
		return String(!!(h && !h.classList.contains('hidden') && h.getBoundingClientRect().height > 0));
	`); got != "false" {
		t.Fatalf("mouse hover showed while hover=false: %s", got)
	}

	// Press ⌃J through the window keymap: the hover popup must open at the
	// cursor with bqpls's column type info even though mouse hover is off.
	pressCtrlJ := func() {
		t.Helper()

		var handled bool

		onMain(t, func() {
			handled = s.handleKey(appkit.KeyEvent{
				Chars:     "j",
				Unshifted: "j",
				Flags:     app.ModCtrl.AppKitMask(),
			})
		})

		if !handled {
			t.Fatal("⌃J was not handled by the window keymap")
		}
	}

	pressCtrlJ()

	hoverText := eval(`
		await waitFor(() => {
			const h = document.querySelector('.monaco-hover');
			return h && !h.classList.contains('hidden') && h.textContent.trim().length > 0;
		});
		return document.querySelector('.monaco-hover').textContent.trim();
	`)
	if !strings.Contains(hoverText, "INT64") {
		t.Fatalf("⌃J hover text = %q, want INT64", hoverText)
	}

	// A second ⌃J focuses the hover widget and focus stays there (focusNow
	// must not pull focus back to Monaco's textarea).
	pressCtrlJ()

	if got := eval(`
		const inHover = () => !!(document.activeElement && document.activeElement.closest('.monaco-hover'));
		const deadline = Date.now() + 3000;
		while (Date.now() < deadline && !inHover()) {
			await new Promise(r => setTimeout(r, 20));
		}
		await new Promise(r => setTimeout(r, 150));
		return JSON.stringify({
			inHover: inHover(),
			active: document.activeElement && document.activeElement.className,
		});
	`); !strings.Contains(got, `"inHover":true`) {
		t.Fatalf("second ⌃J did not keep hover focused: %s", got)
	}

	// Turning hover back on restores Monaco's hover.enabled to "on".
	onMain(t, func() {
		opts, _ := app.EditorOptions(map[string]any{"editor": map[string]any{"hover": true}})
		s.Editor.SetOptions(opts)
	})

	if got := eval(`
		await waitFor(() => ed.getOption(monaco.editor.EditorOption.hover).enabled === 'on');
		return ed.getOption(monaco.editor.EditorOption.hover).enabled;
	`); got != "on" {
		t.Fatalf("hover=true: Monaco hover.enabled = %q, want on", got)
	}

	if errs, boot := s.Editor.Diagnostics(); len(errs) != 0 || boot != "" {
		t.Fatalf("editor diagnostics: %v, %s", errs, boot)
	}
}

func TestVimKHoverAndDismiss(t *testing.T) {
	const sql = "WITH t AS (SELECT 1 AS order_count)\nSELECT COUNT(order_count) AS c, order_count + 1, order_count FROM t"

	cfgPath := t.TempDir() + "/config.toml"
	writeVimTestConfig(t, cfgPath, true, true)
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, _ := newLibraryShell(t, sql)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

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

	eval := ghostPage(t, s)

	waitHoverVisible := func(label, wantSubstr string) {
		t.Helper()

		got := eval(`
			const want = ` + "`" + wantSubstr + "`" + `;
			await waitFor(() => {
				const h = document.querySelector('.monaco-hover');
				const hc = ed.getContribution('editor.contrib.contentHover');
				return !!(hc && hc.isHoverVisible && h && !h.classList.contains('hidden') && h.textContent.includes(want));
			});
			return document.querySelector('.monaco-hover').textContent.trim();
		`)
		if !strings.Contains(got, wantSubstr) {
			t.Fatalf("%s: hover text = %q, want substring %q", label, got, wantSubstr)
		}
	}

	waitHoverHidden := func(label string) {
		t.Helper()

		got := eval(`
			await waitFor(() => {
				const hc = ed.getContribution('editor.contrib.contentHover');
				const h = document.querySelector('.monaco-hover');
				return !(hc && hc.isHoverVisible) && (!h || h.classList.contains('hidden') || h.getBoundingClientRect().height === 0);
			});
			return 'hidden';
		`)
		if got != "hidden" {
			t.Fatalf("%s: hover stayed visible: %q", label, got)
		}
	}

	// 1. K on a function (COUNT) shows function docs; moving cursor (l) hides it.
	eval(`ed.setPosition({ lineNumber: 2, column: 9 }); key('K', 'KeyK', 75, { shiftKey: true });`)
	waitHoverVisible("K on COUNT", "Function COUNT")
	eval(`key('l', 'KeyL', 76);`)
	waitHoverHidden("l move after COUNT")

	// 2. K on an expression with a linter warning (AL03 MarkerHover on order_count + 1)
	// opens hover, and Esc MUST hide it (regression: previously MarkerHover stuck permanently).
	eval(`ed.setPosition({ lineNumber: 2, column: 36 }); key('K', 'KeyK', 75, { shiftKey: true });`)
	waitHoverVisible("K on linter warning", "AL03")
	eval(`key('Escape', 'Escape', 27);`)
	waitHoverHidden("Esc after MarkerHover")

	// 3. K on a clean column (order_count at col 52) shows INT64; K a second time
	// at the same position focuses the hover; Esc closes the focused hover and
	// returns focus to the editor.
	eval(`ed.setPosition({ lineNumber: 2, column: 52 }); key('K', 'KeyK', 75, { shiftKey: true });`)
	waitHoverVisible("K on column", "INT64")
	eval(`key('K', 'KeyK', 75, { shiftKey: true });`)

	if got := eval(`
		await waitFor(() => !!(document.activeElement && document.activeElement.closest('.monaco-hover')));
		return 'focused';
	`); got != "focused" {
		t.Fatalf("second K did not focus hover: %q", got)
	}

	eval(`key('Escape', 'Escape', 27);`)
	waitHoverHidden("Esc on focused hover")

	if got := eval(`return String(ed.hasTextFocus());`); got != "true" {
		t.Fatalf("Esc on focused hover did not return focus to editor: %q", got)
	}

	// 4. K on a CTE/table reference (FROM t at col 67) shows CTE info; moving cursor hides it.
	eval(`ed.setPosition({ lineNumber: 2, column: 67 }); key('K', 'KeyK', 75, { shiftKey: true });`)
	waitHoverVisible("K on CTE t", "order_count")
	eval(`key('h', 'KeyH', 72);`)
	waitHoverHidden("h move after CTE")

	// 5. After toggling [ui.editor] hover = false (which re-hooks Monaco's
	// ContentHoverController._onKeyDown after bqui-vim.js), K still opens hover
	// and Esc still hides it.
	onMain(t, func() {
		opts, _ := app.EditorOptions(map[string]any{
			"editor": map[string]any{"hover": false},
			"vim":    map[string]any{"editor": true, "navigation": true},
		})
		s.Editor.SetOptions(opts)
	})
	eval(`
		await waitFor(() => ed.getOption(monaco.editor.EditorOption.hover).enabled === 'off');
		ed.setPosition({ lineNumber: 2, column: 52 });
		key('K', 'KeyK', 75, { shiftKey: true });
	`)
	waitHoverVisible("K with hover=false", "INT64")
	eval(`key('Escape', 'Escape', 27);`)
	waitHoverHidden("Esc with hover=false")

	if errs, boot := s.Editor.Diagnostics(); len(errs) != 0 || boot != "" {
		t.Fatalf("editor diagnostics: %v, %s", errs, boot)
	}
}
