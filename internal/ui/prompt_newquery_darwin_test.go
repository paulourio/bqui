//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// TestPromptNewQuery checks that sidebar New Query… actions (folder menu,
// root menu, toolbar button) prompt for a filename pre-filled with the next
// Untitled-N using RenameQuery's naming and collision rules, while ⌘N
// (Shell.NewQuery) stays instant without prompting.
func TestPromptNewQuery(t *testing.T) {
	// 1. Empty unmanaged folder: cancelling or entering a blank name creates
	// zero files on disk.
	emptyRoot := t.TempDir()
	emptyShell, _ := openUnmanagedShell(t, emptyRoot)
	defer onMain(t, func() { objc.Msg(emptyShell.Window, "close") })

	onMain(t, func() {
		var gotMsg, gotInfo, gotVal string
		emptyShell.SetPrompt(func(msg, info, val string) (string, bool) {
			gotMsg, gotInfo, gotVal = msg, info, val

			return "", false
		})
		defer emptyShell.SetPrompt(nil)

		emptyShell.PromptNewQueryIn("")
		if gotMsg != "New Query" || gotInfo != "" || gotVal != "Untitled-1" {
			t.Errorf("root prompt = (%q, %q, %q), want (New Query, \"\", Untitled-1)", gotMsg, gotInfo, gotVal)
		}

		emptyShell.SetPrompt(func(_, _, _ string) (string, bool) { return "   ", true })
		emptyShell.PromptNewQueryIn("")
	})

	if entries, err := os.ReadDir(emptyRoot); err != nil || len(entries) != 0 {
		t.Fatalf("cancel/blank created files in empty folder: %v (%v)", entries, err)
	}

	// 2. Populated folder: prompt pre-fill, cancel, accept default, typed name,
	// custom title with / and :, duplicate rejection, sidebar menus/button, and
	// ⌘N control.
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	finDir := filepath.Join(repo, "finance")
	if err := os.MkdirAll(finDir, 0o755); err != nil {
		t.Fatal(err)
	}

	seedPath := filepath.Join(finDir, "existing.sql")
	if err := os.WriteFile(seedPath, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s, lib := openUnmanagedShell(t, repo)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	onMain(t, func() {
		s.OpenLibraryQuery(seedPath)
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
		s.unified.Refresh()

		// Folder context menu in UnifiedSidebar and WorkbooksPane offers "New Query…"
		// and routes to PromptNewQueryIn(leaf.Name).
		folderRow, ok := rowByKey(s.unified, "dir:finance")
		if !ok {
			t.Fatal("missing dir:finance row in unified sidebar")
		}

		folderMenu := s.unified.menu(folderRow)
		idx := slices.IndexFunc(folderMenu, func(m appkit.MenuItem) bool { return m.Title == "New Query…" })
		if idx < 0 {
			t.Fatalf("folder menu missing New Query…: %q", menuTitles(folderMenu))
		}

		var asked string
		s.SetPrompt(func(msg, info, val string) (string, bool) {
			asked = msg + "|" + info + "|" + val

			return "", false
		})
		defer s.SetPrompt(nil)

		// Cancel via folder context menu creates nothing and leaves existing.sql open.
		folderMenu[idx].Run()
		if asked != "New Query in “finance”||Untitled-1" {
			t.Errorf("folder menu prompt = %q, want New Query in “finance”||Untitled-1", asked)
		}

		if cur, _ := s.Workspace.CurrentQuery(); store.CanonicalPath(cur.Path) != store.CanonicalPath(seedPath) {
			t.Errorf("cancel switched open query to %s", cur.Path)
		}

		// Accept pre-filled default creates Untitled-1.sql; next prompt suggests Untitled-2.
		s.SetPrompt(func(_, _, val string) (string, bool) { return val, true })
		folderMenu[idx].Run()

		cur, ok := s.Workspace.CurrentQuery()
		if !ok || cur.Workbook != "finance" || cur.Name != "Untitled-1" {
			t.Fatalf("accepted default = %+v (%v), want finance/Untitled-1", cur, ok)
		}

		// Typed name with .sql extension strips extension.
		var nextPreFill string
		s.SetPrompt(func(_, _, val string) (string, bool) {
			nextPreFill = val

			return "monthly.sql", true
		})
		s.PromptNewQueryIn("finance")

		if nextPreFill != "Untitled-2" {
			t.Errorf("second prompt pre-fill = %q, want Untitled-2", nextPreFill)
		}

		cur, ok = s.Workspace.CurrentQuery()
		if !ok || cur.Workbook != "finance" || cur.Name != "monthly" || filepath.Base(cur.Path) != "monthly.sql" {
			t.Fatalf("typed monthly.sql = %+v (%v)", cur, ok)
		}

		// Custom display title with / and : sanitizes filename and keeps title.
		s.SetPrompt(func(_, _, _ string) (string, bool) { return "Q4: Revenue / Margin", true })
		s.PromptNewQueryIn("finance")

		customCur, ok := s.Workspace.CurrentQuery()
		if !ok || customCur.DisplayTitle() != "Q4: Revenue / Margin" {
			t.Fatalf("custom title query = %+v (%v)", customCur, ok)
		}

		if strings.ContainsAny(filepath.Base(customCur.Path), "/:") {
			t.Errorf("sanitized filename kept invalid chars: %s", customCur.Path)
		}

		// Duplicate plain name and duplicate custom title both fail without creating -2.
		beforeQs, _, _ := lib.Queries("finance")
		if s.CreateNamedQueryIn("finance", "monthly") {
			t.Error("CreateNamedQueryIn accepted duplicate plain name")
		}

		if s.CreateNamedQueryIn("finance", "Q4: Revenue / Margin") {
			t.Error("CreateNamedQueryIn accepted duplicate custom title")
		}

		if afterQs, _, _ := lib.Queries("finance"); len(afterQs) != len(beforeQs) {
			t.Errorf("duplicate created files: got %d, want %d", len(afterQs), len(beforeQs))
		}

		if cur, _ := s.Workspace.CurrentQuery(); cur.Path != customCur.Path {
			t.Errorf("duplicate changed open query to %s", cur.Path)
		}

		// Root context menu offers "New Query…" and prompts for the root folder.
		rootMenu := s.Workbooks.menu(0)
		rootIdx := slices.IndexFunc(rootMenu, func(m appkit.MenuItem) bool { return m.Title == "New Query…" })
		if rootIdx < 0 {
			t.Fatalf("root menu missing New Query…: %q", menuTitles(rootMenu))
		}

		asked = ""
		s.SetPrompt(func(msg, info, val string) (string, bool) {
			asked = msg + "|" + info + "|" + val

			return "root_q", true
		})
		rootMenu[rootIdx].Run()

		if asked != "New Query||Untitled-1" {
			t.Errorf("root menu prompt = %q, want New Query||Untitled-1", asked)
		}

		if cur, _ := s.Workspace.CurrentQuery(); cur.Workbook != "" || cur.Name != "root_q" {
			t.Errorf("root new query = %+v, want root_q at root", cur)
		}

		// Toolbar button has "New Query…" tooltip and triggers the prompt.
		if tip := objc.GoString(objc.Msg(s.Workbooks.newQueryBtn, "toolTip")); tip != "New Query…" {
			t.Errorf("newQueryBtn tooltip = %q, want New Query…", tip)
		}

		prompted := false
		s.SetPrompt(func(_, _, _ string) (string, bool) {
			prompted = true

			return "", false
		})
		objc.Msg(s.Workbooks.newQueryBtn, "performClick:", objc.Nil)
		if !prompted {
			t.Error("clicking newQueryBtn did not invoke prompt")
		}

		// Control: ⌘N (Shell.NewQuery) stays instant and does NOT prompt.
		prompted = false
		s.NewQuery()
		if prompted {
			t.Error("Shell.NewQuery (⌘N) unexpectedly invoked prompt")
		}

		if cur, _ := s.Workspace.CurrentQuery(); cur.Name != "Untitled-1" {
			t.Errorf("Shell.NewQuery created %q, want Untitled-1", cur.Name)
		}
	})
}
