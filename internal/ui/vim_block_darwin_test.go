//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

func TestVimVisualBlockEditor(t *testing.T) {
	const initial = "SELECT col_a,\n       col_b,\n       col_c\nFROM orders"

	s, _ := newVimTestShell(t, initial)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	onMain(t, func() { s.Editor.Focus() })

	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}

	eval := ghostPage(t, s)

	// Place cursor at (1, 8) on 'c' of col_a and press real Control+V.
	eval(`ed.setPosition({ lineNumber: 1, column: 8 });`)

	onMain(t, func() {
		sendVimKey(s.Window, "v", appkit.ModControl)
	})

	waitMain(t, "status bar shows V-BLOCK", func() bool {
		return s.Bar.VimStatusText() == "V-BLOCK"
	})

	blockStateJS := `
		var p = ed.getPosition();
		var sels = ed.getSelections();
		var decos = m.getAllDecorations()
			.filter(function (d) { return d.options && d.options.className === 'bqui-vim-block-sel'; })
			.map(function (d) { return d.range.startLineNumber + ':' + d.range.startColumn + '-' + d.range.endLineNumber + ':' + d.range.endColumn; })
			.sort()
			.join(',');
		return p.lineNumber + ':' + p.column + '|n=' + sels.length + '|empty=' + sels[0].isEmpty() + '|' + decos;
	`

	// Pressing Ctrl+V on (1, 8) must keep cursor on (1, 8) and highlight only col 8.
	if got := eval(blockStateJS); got != "1:8|n=1|empty=true|1:8-1:9" {
		t.Fatalf("after Ctrl+V at (1,8): got %q, want %q", got, "1:8|n=1|empty=true|1:8-1:9")
	}

	// Move down 2 lines, left 1, right 1 (back to only col 8), right 1, left 1 (back to only col 8).
	eval(`key('j', 'KeyJ', 74); key('j', 'KeyJ', 74);`)
	if got := eval(blockStateJS); got != "3:8|n=1|empty=true|1:8-1:9,2:8-2:9,3:8-3:9" {
		t.Fatalf("after jj: got %q, want %q", got, "3:8|n=1|empty=true|1:8-1:9,2:8-2:9,3:8-3:9")
	}
	eval(`key('h', 'KeyH', 72);`)
	if got := eval(blockStateJS); got != "3:7|n=1|empty=true|1:7-1:9,2:7-2:9,3:7-3:9" {
		t.Fatalf("after h: got %q, want %q", got, "3:7|n=1|empty=true|1:7-1:9,2:7-2:9,3:7-3:9")
	}
	eval(`key('l', 'KeyL', 76);`)
	if got := eval(blockStateJS); got != "3:8|n=1|empty=true|1:8-1:9,2:8-2:9,3:8-3:9" {
		t.Fatalf("after h then l (back to original column): got %q, want %q", got, "3:8|n=1|empty=true|1:8-1:9,2:8-2:9,3:8-3:9")
	}
	eval(`key('l', 'KeyL', 76);`)
	if got := eval(blockStateJS); got != "3:9|n=1|empty=true|1:8-1:10,2:8-2:10,3:8-3:10" {
		t.Fatalf("after l: got %q, want %q", got, "3:9|n=1|empty=true|1:8-1:10,2:8-2:10,3:8-3:10")
	}
	eval(`key('h', 'KeyH', 72);`)
	if got := eval(blockStateJS); got != "3:8|n=1|empty=true|1:8-1:9,2:8-2:9,3:8-3:9" {
		t.Fatalf("after l then h (back to original column): got %q, want %q", got, "3:8|n=1|empty=true|1:8-1:9,2:8-2:9,3:8-3:9")
	}

	// Extend 3 columns right ("col_" across lines 1..3), press 'c', type "ord_", Esc.
	eval(`
		key('l', 'KeyL', 76);
		key('l', 'KeyL', 76);
		key('l', 'KeyL', 76);
		key('c', 'KeyC', 67);
	`)

	waitMain(t, "V-BLOCK c enters INSERT", func() bool {
		return s.Bar.VimStatusText() == "INSERT"
	})

	if decos := eval(`return String(m.getAllDecorations().filter(function (d) { return d.options && d.options.className === 'bqui-vim-block-sel'; }).length);`); decos != "0" {
		t.Fatalf("expected block highlight cleared on entering INSERT, got %s", decos)
	}

	eval(`
		type('ord_');
		key('Escape', 'Escape', 27);
	`)

	waitMain(t, "Esc returns to NORMAL", func() bool {
		return s.Bar.VimStatusText() == "NORMAL"
	})

	const wantChanged = "SELECT ord_a,\n       ord_b,\n       ord_c\nFROM orders"
	if got := eval(`return m.getValue();`); got != wantChanged {
		t.Fatalf("after V-BLOCK change:\ngot:\n%s\nwant:\n%s", got, wantChanged)
	}

	if cursors := eval(`return String(ed.getSelections().length);`); cursors != "1" {
		t.Fatalf("expected 1 cursor after Esc from V-BLOCK insert, got %s", cursors)
	}

	// Single 'u' undoes the entire block change + insert in one step.
	eval(`key('u', 'KeyU', 85);`)

	if got := eval(`return m.getValue();`); got != initial {
		t.Fatalf("after single u undo:\ngot:\n%s\nwant:\n%s", got, initial)
	}

	if errs, boot := s.Editor.Diagnostics(); len(errs) != 0 || boot != "" {
		t.Fatalf("editor diagnostics: %v, %s", errs, boot)
	}
}
