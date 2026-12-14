//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/settings"
	"github.com/paulourio/bqui/internal/store"
)

// Settings shown from window 1 keeps its Library tab on window 1's library
// after window 2, on another library, becomes main: a write goes to that
// library and its reload shows the same file. The reload used to follow the
// main window, so the tab flipped to library 2 right after writing library
// 1. Showing Settings from window 2
// binds it to library 2 (control).
func TestSettingsStaysOnTheLibraryItWasShownFor(t *testing.T) {
	w1, lib1, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, w1.Close)

	lib2, err := store.OpenLibrary(filepath.Join(t.TempDir(), "lib2"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	var w2 *Shell

	defer onMain(t, func() {
		if w2 != nil {
			w2.Close()
		}
	})

	// t.Fatal must not run inside onMain: it would leave the main thread
	// waiting.
	onMain(t, func() {
		w2 = w1.NewWindow()
		if w2 == nil {
			t.Error("NewWindow returned nil")

			return
		}

		if err := w2.switchLibraryInPlace(lib2); err != nil {
			t.Error(err)

			return
		}

		w1.ShowPreferences()

		p := w1.prefs
		defer objc.Msg(p.window, "orderOut:", objc.Nil)

		p.tabs.Select(int(settings.LevelLibrary))
		p.selectTab(int(settings.LevelLibrary))

		if p.view == nil || filepath.Clean(p.view.Tab.Dir) != filepath.Clean(lib1.Root) {
			dir := "no view"
			if p.view != nil {
				dir = p.view.Tab.Dir
			}

			t.Errorf("Library tab shows %s, want library 1 %s", dir, lib1.Root)

			return
		}

		w1.last = w2 // window 2 becomes the main one (tests have no NSApp main window)
		if w1.Main() != w2 {
			t.Error("window 2 is not main")

			return
		}

		p.commit("format.soft_max_cols", int64(100))

		if got := filepath.Clean(p.view.Tab.Dir); got != filepath.Clean(lib1.Root) {
			t.Errorf("after the write the tab shows %s, want library 1 %s", got, lib1.Root)
		}

		// Window 1 closes; Settings stays on library 1 instead of falling
		// back to the main window's library 2.
		w1.Close()
		p.commit("format.indentation", int64(4))

		if got := filepath.Clean(p.view.Tab.Dir); got != filepath.Clean(lib1.Root) {
			t.Errorf("after window 1 closed, the tab shows %s, want library 1 %s", got, lib1.Root)
		}

		if flash := appkit.StringValue(p.status); !strings.Contains(flash, "format.indentation") {
			t.Errorf("status line %q after window 1 closed, want the saved key", flash)
		}

		// Control: shown from window 2, Settings follows library 2.
		w2.ShowPreferences()

		if got := filepath.Clean(p.view.Tab.Dir); got != filepath.Clean(lib2.Root) {
			t.Errorf("shown from window 2, the Library tab shows %s, want library 2 %s", got, lib2.Root)
		}
	})

	if t.Failed() {
		return
	}

	if b, err := os.ReadFile(settings.FolderTab(settings.LevelLibrary, lib1.Root).Path); err != nil ||
		!strings.Contains(string(b), "soft_max_cols = 100") || !strings.Contains(string(b), "indentation = 4") {
		t.Errorf("library 1's file: %q, %v; want soft_max_cols = 100 and indentation = 4", b, err)
	}

	if _, err := os.Stat(settings.FolderTab(settings.LevelLibrary, lib2.Root).Path); !os.IsNotExist(err) {
		t.Errorf("library 2's file exists (%v); the write must not reach it", err)
	}
}

// Settings takes ⌘S, ⌘F and ⌘W only with no other modifier held: ⌃⌘F
// (Enter Full Screen), ⇧⌘S and ⌥⌘W go on to the menu.
func TestSettingsShortcutsTakeOnlyCommand(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	onMain(t, func() {
		s.ShowPreferences()

		p := s.prefs
		win := p.window
		objc.Retain(win)

		defer objc.Release(win)
		defer objc.Msg(win, "orderOut:", objc.Nil)

		key := func(chars string, flags uint64) bool {
			return p.keyEquivalent(appkit.KeyEvent{Chars: chars, Flags: flags})
		}

		cmd, ctrl, opt, shift := appkit.ModCommand, appkit.ModControl, appkit.ModOption, appkit.ModShift

		if key("f", ctrl|cmd) {
			t.Error("⌃⌘F taken by Settings, want it left to Enter Full Screen")
		}

		if !key("f", cmd) {
			t.Error("⌘F not taken in the list")
		}

		p.modes.Select(settingsModeTOML)
		p.showTOML(0)

		if key("s", shift|cmd) {
			t.Error("⇧⌘S taken by Settings")
		}

		if !key("s", cmd) {
			t.Error("⌘S not taken in the TOML view")
		}

		if key("w", opt|cmd) || !objc.Send[bool](win, "isVisible") {
			t.Error("⌥⌘W taken by Settings")
		}

		if !key("w", cmd) {
			t.Error("⌘W not taken")
		}
	})
}

// Picking another workbook in Settings changes the selection only after
// the dirty check: Cancel keeps the workbook index, the workbook and the
// shown view in step.
func TestSettingsWorkbookCancelKeepsSelection(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	fillWorkbook(t, lib, "wb_other", 1)

	var setupErr error
	onMain(t, func() {
		s.ShowPreferences()
		p := s.prefs
		if err := p.ensureWeb(); err != nil {
			setupErr = err

			return
		}
		defer func() {
			p.dirty = false
			objc.Msg(p.window, "close")
		}()
		p.selectTab(int(settings.LevelWorkbook))
		origIdx := p.wbIndex
		origDir := p.view.Tab.Dir

		otherIdx := -1
		for i, dir := range p.workbooks {
			if strings.HasSuffix(dir, "wb_other") {
				otherIdx = i
				break
			}
		}
		if otherIdx < 0 || otherIdx == origIdx {
			t.Errorf("missing second workbook in %v", p.workbooks)

			return
		}

		p.dirty = true
		p.confirm = func(string, string, ...string) int { return alertSecond + 1 } // Cancel

		appkit.ChoosePopUpItem(p.workbook, otherIdx)

		_, envTab := p.env(p.view.Tab.Level)
		if p.wbIndex != origIdx || appkit.PopUpIndex(p.workbook) != origIdx {
			t.Errorf("expected wbIndex=%d and popup=%d after Cancel, got wbIndex=%d popup=%d",
				origIdx, origIdx, p.wbIndex, appkit.PopUpIndex(p.workbook))
		}
		if p.view.Tab.Dir != origDir || envTab.Dir != origDir {
			t.Errorf("expected p.view.Tab.Dir=%q == envTab.Dir=%q == %q after Cancel",
				p.view.Tab.Dir, envTab.Dir, origDir)
		}
	})
	if setupErr != nil {
		t.Fatal(setupErr)
	}
}
