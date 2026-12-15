//go:build darwin

package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/help"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

func newVimTestShell(t *testing.T, initialSQL string) (*Shell, *app.FakeBackend) {
	t.Helper()

	loader := userFileLoader(t)
	if err := app.SetUserKeys(loader.UserConfigPath(), "ui.vim", []app.UserKey{
		{Name: "editor", Value: true},
		{Name: "navigation", Value: true},
	}); err != nil {
		t.Fatal(err)
	}

	var fake *app.FakeBackend
	s, _, _ := newLibraryShellWith(t, func(o *Options) {
		fake, _ = o.Backend.(*app.FakeBackend)
		o.Config = loader
	}, initialSQL)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.setPaneCollapsed(sidebarItem, false)
		s.setPaneCollapsed(inspectorItem, false)
	})
	waitKeyWindow(t, s.Window)

	waitMain(t, "vim config active", func() bool {
		return s.vimCfg.Editor && s.vimCfg.Navigation && s.vim.enabled
	})

	return s, fake
}

func TestVimWhichKeyAndKeymapsPicker(t *testing.T) {
	s, fake := newVimTestShell(t, "SELECT 1;")

	defer onMain(t, func() {
		s.closePicker()
		s.CloseHelp()
		objc.Msg(s.Window, "close")
	})

	origDelay := whichKeyDelay
	whichKeyDelay = 35 * time.Millisecond
	t.Cleanup(func() {
		onMain(t, func() { whichKeyDelay = origDelay })
	})

	showPartitions(t, s, fake, app.KindTable, "events")
	partitionsDone(t, s, "events partitions")

	// 1. '?' in Inspector Partitions opens instant local which-key sheet; Esc closes sheet without leaving pane.
	onMain(t, func() {
		ip, ok := inspectorVimPane(s.Window, s.Inspector)
		if !ok || !ip.focus() {
			t.Fatal("failed to focus Inspector Partitions")
		}

		sendVimKey(s.Window, "?", appkit.ModShift)
		if !s.vim.whichKey.sheetActive() {
			t.Fatal("'?' did not open instant local which-key sheet")
		}

		if !strings.Contains(s.vim.whichKey.title, "Inspector · Partitions") {
			t.Errorf("which-key title = %q, want Inspector · Partitions", s.vim.whichKey.title)
		}

		sendVimKey(s.Window, "\x1b", 0)
		if s.vim.whichKey.active() {
			t.Error("Esc did not dismiss local which-key sheet")
		}

		if objc.Msg(s.Window, "firstResponder") != s.Inspector.PartitionsPane().Table.View {
			t.Error("Esc dismissing which-key sheet unexpectedly left Partitions focus")
		}
	})

	// 2. Delayed prefix popup (~35 ms in test) on '<leader>s' shows '+Search', then 'k' opens Keymaps picker.
	onMain(t, func() {
		sendVimKey(s.Window, " ", 0)
		sendVimKey(s.Window, "s", 0)
	})

	waitMain(t, "delayed which-key prefix popup", func() bool {
		return s.vim.whichKey.active() && !s.vim.whichKey.sheet && strings.Contains(s.vim.whichKey.title, "␣s")
	})

	onMain(t, func() {
		sendVimKey(s.Window, "k", 0)
	})

	waitMain(t, "<leader>sk opened Keymaps picker and hid which-key", func() bool {
		return s.keymapsWin != nil && !s.vim.whichKey.active()
	})

	// 3. Keymaps picker prioritizes Partitions first, filters live, and executes Help ▸ Vim Mode on Enter.
	onMain(t, func() {
		w := s.keymapsWin
		if len(w.rows) == 0 || w.rows[0].Context != "Inspector · Partitions" {
			t.Errorf("initial Keymaps rows[0] = %+v, want Inspector · Partitions context first", w.rows[0])
		}

		w.filter("partition new query")
		if len(w.rows) == 0 || w.rows[0].Keys != "Q" {
			t.Fatalf("Keymaps filter 'partition new query' = %+v, want Q first", w.rows)
		}

		w.filter("bqui.helpVim")
		if len(w.rows) == 0 || w.rows[0].AppCommand != "bqui.helpVim" {
			t.Fatalf("Keymaps filter 'bqui.helpVim' = %+v, want bqui.helpVim", w.rows)
		}

		w.activate()
	})

	waitMain(t, "Keymaps Enter opened Help ▸ Vim Mode", func() bool {
		_, pages := s.HelpWindow()

		return s.keymapsWin == nil && slices.Contains(pages, help.VimMode.File())
	})
}

func TestVimPartitionsAndInspectorWorkflows(t *testing.T) {
	s, fake := newVimTestShell(t, "")

	var poppedMenus [][]string
	var pendingMenuItems []appkit.MenuItem
	appkit.SetPopUpMenuHook(func(items []appkit.MenuItem) bool {
		var titles []string
		for _, it := range items {
			if it.Title != "" {
				titles = append(titles, it.Title)
			}
		}
		poppedMenus = append(poppedMenus, titles)
		pendingMenuItems = items

		return true
	})

	defer onMain(t, func() {
		appkit.SetPopUpMenuHook(nil)
		objc.Msg(s.Window, "close")
	})

	showPartitions(t, s, fake, app.KindTable, "events")
	partitionsDone(t, s, "events partitions")

	// 1. Partitions: 'm' opens row context menu ("Query Partition") and 'c' opens column header menu ("Format").
	onMain(t, func() {
		s.Editor.SetText("")
		ip, ok := inspectorVimPane(s.Window, s.Inspector)
		if !ok || !ip.focus() {
			t.Fatal("failed to focus Partitions grid")
		}

		poppedMenus = nil
		sendVimKey(s.Window, "m", 0)
	})

	waitMain(t, "'m' popped row context menu", func() bool {
		return len(poppedMenus) == 1 && slices.Contains(poppedMenus[0], queryPartitionTitle)
	})

	onMain(t, func() {
		poppedMenus = nil
		sendVimKey(s.Window, "c", 0)
	})

	waitMain(t, "'c' popped column header menu", func() bool {
		return len(poppedMenus) == 1 && len(poppedMenus[0]) > 0
	})

	// 2. Partitions: 'Enter' queries selected partition in current query; 'V' + 'j' + 'Q' queries 2 partitions in a NEW query.
	onMain(t, func() {
		ip, _ := inspectorVimPane(s.Window, s.Inspector)
		ip.focus()
		sendVimKey(s.Window, "\r", 0)
	})

	waitMain(t, "Enter wrote single partition query into editor", func() bool {
		sql := s.Workspace.Tab().SQL

		return strings.Contains(sql, "events") && strings.Contains(sql, "2026-12-10")
	})

	initialDoc := ""
	onMain(t, func() {
		initialDoc = s.Workspace.DocKey()
		ip, _ := inspectorVimPane(s.Window, s.Inspector)
		ip.focus()
		s.Inspector.PartitionsPane().Table.JumpRow(0, false)

		sendVimKey(s.Window, "V", appkit.ModShift)
		if got := s.Bar.VimStatusText(); got != "V-LINE · INSPECTOR" {
			t.Errorf("V status = %q, want V-LINE · INSPECTOR", got)
		}

		sendVimKey(s.Window, "j", 0)
		if rows := s.Inspector.PartitionsPane().Table.SelectedRows(); len(rows) != 2 {
			t.Fatalf("V + j selected rows = %v, want 2 rows", rows)
		}

		sendVimKey(s.Window, "Q", appkit.ModShift)
	})

	waitMain(t, "V + j + Q opened new query with multi-partition BETWEEN filter", func() bool {
		sql := s.Workspace.Tab().SQL

		return s.Workspace.DocKey() != initialDoc &&
			strings.Contains(sql, "2026-12-09") &&
			strings.Contains(sql, "2026-12-10")
	})

	// 3. Multi-table View ("v_joined"): 't' in Partitions opens base-table picker; 'Enter' in Preview runs LoadViewPreview.
	showPartitions(t, s, fake, app.KindView, "v_joined")
	partitionsDone(t, s, "v_joined hourly partitions")

	onMain(t, func() {
		poppedMenus = nil
		pendingMenuItems = nil
		ip, _ := inspectorVimPane(s.Window, s.Inspector)
		ip.focus()
		sendVimKey(s.Window, "t", 0)
	})

	waitMain(t, "'t' opened view base-table picker menu", func() bool {
		return len(poppedMenus) == 1 && len(pendingMenuItems) == 2
	})

	onMain(t, func() {
		pendingMenuItems[1].Run()
	})

	waitPreview(t, "picker switched v_joined to events partitions", func() bool {
		snap, ok := s.Inspector.PartitionsPane().Snapshot()

		return ok && snap.State == app.RunDone && strings.HasSuffix(snap.Title, ".events")
	})

	onMain(t, func() {
		s.Inspector.SelectSegment(segPreview)
		if !s.Inspector.ViewPromptVisible() {
			t.Fatal("expected view dry-run prompt on v_joined Preview tab")
		}

		ip, ok := inspectorVimPane(s.Window, s.Inspector)
		if !ok || !ip.focus() {
			t.Fatal("failed to focus view preview prompt")
		}

		sendVimKey(s.Window, "\r", 0)
	})

	waitPreview(t, "Enter on view prompt started view preview", func() bool {
		return !s.Inspector.ViewPromptVisible()
	})

	// 4. Schema ('yy' name vs 'Y' path), Details ('{' / '}' section jump), and Row Inspector ('-' back to table).
	showPartitions(t, s, fake, app.KindTable, "events")
	onMain(t, func() {
		s.Inspector.SelectSegment(segSchema)
		ip, ok := inspectorVimPane(s.Window, s.Inspector)
		if !ok || !ip.focus() {
			t.Fatal("failed to focus Schema outline")
		}

		appkit.CopyToPasteboard("")
		sendVimKey(s.Window, "y", 0)
		sendVimKey(s.Window, "y", 0)
		if got := appkit.PasteboardString(); got == "" {
			t.Error("Schema yy did not copy field name")
		}

		s.Inspector.SelectSegment(segDetails)
		ip, ok = inspectorVimPane(s.Window, s.Inspector)
		if !ok || !ip.focus() {
			t.Fatal("failed to focus Details outline")
		}

		beforeSel := s.Inspector.DetailsOutline().Selected()
		sendVimKey(s.Window, "}", appkit.ModShift)
		if afterSel := s.Inspector.DetailsOutline().Selected(); afterSel == 0 || afterSel == beforeSel {
			t.Errorf("Details '}' did not jump to next section (before=%d after=%d)", beforeSel, afterSel)
		}

		// Open Row Inspector in JSON mode, focus it, copy JSON, and press '-' to return to inspected table.
		fields := []results.Field{{Name: "event_id", Type: "STRING"}}
		s.Inspector.ShowRowJSON(fields, []any{"evt-42"}, 0)
	})

	waitMain(t, "Row Inspector JSON shown", func() bool {
		return s.Inspector.ShowsRowJSON()
	})

	onMain(t, func() {
		ip, ok := inspectorVimPane(s.Window, s.Inspector)
		if !ok || !ip.focus() {
			t.Fatal("failed to focus Row Inspector JSON view")
		}

		sendVimKey(s.Window, "-", 0)
		if s.Inspector.ShowsRowJSON() || s.Inspector.Current().Name != "events" {
			t.Errorf("'-' did not leave Row Inspector back to events (current=%+v)", s.Inspector.Current())
		}
	})
}
