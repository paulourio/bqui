//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

func TestTrimTrailingSpacesOnSave(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv(bqconfig.UserConfigEnv, cfgPath)

	s, _, qs := newLibraryShell(t, "SELECT 1\n")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.ApplyUserSettings()
	})
	waitKeyWindow(t, s.Window)

	eval := ghostPage(t, s)
	path := qs[0].Path

	// 1. Default true: SaveNow trims trailing spaces and tabs in both Monaco and disk,
	//    and keeps the edit undoable in Monaco.
	const raw = "  SELECT 1   \n\tFROM t\t \n   \nWHERE a = 1  "
	const trimmed = "  SELECT 1\n\tFROM t\n\nWHERE a = 1"

	eval(`
		const ed = window.bqui.editor();
		const m = ed.getModel();
		ed.pushUndoStop();
		ed.executeEdits('test', [{ range: m.getFullModelRange(), text: ` + "`" + raw + "`" + ` }]);
		ed.pushUndoStop();
		ed.setPosition({ lineNumber: 1, column: 14 });
		return m.getValue();
	`)

	// Wait for the change report to reach Go, then test that AutosaveNow does NOT trim.
	waitMain(t, "raw text synced to workspace", func() bool {
		return s.Workspace.Tab().SQL == raw
	})

	if err := s.Workspace.AutosaveNow(); err != nil {
		t.Fatalf("AutosaveNow: %v", err)
	}

	if _, body, err := store.ReadQuery(path); err != nil || body != raw+"\n" {
		t.Fatalf("AutosaveNow trimmed file: got %q (err=%v), want %q", body, err, raw+"\n")
	}

	// Explicit SaveNow trims both Monaco and disk.
	onMain(t, func() { s.SaveNow() })

	waitMain(t, "SaveNow trimmed workspace and file", func() bool {
		_, body, err := store.ReadQuery(path)

		return err == nil && body == trimmed+"\n" && s.Workspace.Tab().SQL == trimmed && !s.Workspace.Unsaved()
	})

	if got := eval(`return window.bqui.editor().getModel().getValue();`); got != trimmed {
		t.Fatalf("Monaco after SaveNow = %q, want %q", got, trimmed)
	}

	if got := eval(`
		const p = window.bqui.editor().getPosition();
		return p.lineNumber + ':' + p.column;
	`); got != "1:11" {
		t.Errorf("cursor after SaveNow = %q, want 1:11", got)
	}

	// Single undo restores the trailing spaces in Monaco.
	if got := eval(`
		const m = window.bqui.editor().getModel();
		m.undo();
		return m.getValue();
	`); got != raw {
		t.Errorf("Monaco after undo = %q, want %q", got, raw)
	}

	// 2. Live-disable via config.toml: SaveNow keeps trailing spaces in both Monaco and disk.
	if err := os.WriteFile(cfgPath, []byte("[ui.editor]\ntrim_trailing_whitespace = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		_ = s.opts.Config.Invalidate()
		s.ApplyUserSettings()
	})

	waitMain(t, "trimTrailing disabled on shell", func() bool {
		return !s.trimTrailing && !s.Workspace.TrimTrailingWhitespace()
	})

	onMain(t, func() { s.SaveNow() })

	waitMain(t, "SaveNow with option off saved raw text", func() bool {
		_, body, err := store.ReadQuery(path)

		return err == nil && body == raw+"\n" && !s.Workspace.Unsaved()
	})

	if got := eval(`return window.bqui.editor().getModel().getValue();`); got != raw {
		t.Fatalf("Monaco with option off = %q, want %q", got, raw)
	}

	// 3. Removing the key restores default true live.
	if err := os.WriteFile(cfgPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		_ = s.opts.Config.Invalidate()
		s.ApplyUserSettings()
	})

	waitMain(t, "trimTrailing restored to true", func() bool {
		return s.trimTrailing && s.Workspace.TrimTrailingWhitespace()
	})

	// 4. SaveAsNow cancelled leaves buffer untouched; SaveQueryTo trims both file and Monaco.
	cancelled := false
	onMain(t, func() {
		s.savePanel = func(string, string, string) (string, bool) {
			cancelled = true

			return "", false
		}
		s.SaveAsNow()
	})

	waitMain(t, "SaveAsNow cancelled", func() bool { return cancelled })

	if got := eval(`return window.bqui.editor().getModel().getValue();`); got != raw {
		t.Fatalf("cancelled SaveAsNow modified Monaco: %q", got)
	}

	copyPath := filepath.Join(t.TempDir(), "trimmed_copy.sql")
	onMain(t, func() {
		s.savePanel = nil
		if !s.SaveQueryTo(copyPath) {
			t.Error("SaveQueryTo failed")
		}
	})

	if _, body, err := store.ReadQuery(copyPath); err != nil || body != trimmed+"\n" {
		t.Fatalf("SaveQueryTo disk = %q (err=%v), want %q", body, err, trimmed+"\n")
	}

	waitForValue := eval(`
		await waitFor(() => window.bqui.editor().getModel().getValue() === ` + "`" + trimmed + "`" + `);
		return window.bqui.editor().getModel().getValue();
	`)
	if waitForValue != trimmed {
		t.Fatalf("Monaco after SaveQueryTo = %q, want %q", waitForValue, trimmed)
	}

	waitMain(t, "workspace clean after SaveQueryTo", func() bool {
		return s.Workspace.Tab().SQL == trimmed && !s.Workspace.Unsaved()
	})
}
