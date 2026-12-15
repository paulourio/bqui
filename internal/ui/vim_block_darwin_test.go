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

	// Extend block 2 rows down and 3 columns right ("col_" across lines 1..3),
	// press 'c' to change block, type "ord_", and press Esc.
	eval(`
		key('j', 'KeyJ', 74);
		key('j', 'KeyJ', 74);
		key('l', 'KeyL', 76);
		key('l', 'KeyL', 76);
		key('l', 'KeyL', 76);
		key('c', 'KeyC', 67);
	`)

	waitMain(t, "V-BLOCK c enters INSERT", func() bool {
		return s.Bar.VimStatusText() == "INSERT"
	})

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
