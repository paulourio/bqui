//go:build darwin

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// fillWorkbook makes a workbook folder holding n empty .sql files.
func fillWorkbook(t *testing.T, lib *store.Library, name string, n int) string {
	t.Helper()

	return fillFolder(t, lib, name, n, 0)
}

// fillFolder makes a workbook folder holding sql empty .sql files and txt
// empty .txt files.
func fillFolder(t *testing.T, lib *store.Library, name string, sql, txt int) string {
	t.Helper()

	dir := filepath.Join(lib.Root, name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	for i := range sql + txt {
		name := fmt.Sprintf("q%05d.sql", i)
		if i >= sql {
			name = fmt.Sprintf("t%05d.txt", i)
		}

		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// testFolderLimit and testTreeBudget stand for store.MaxFolderEntries and
// maxTreeEntries in the tree's tests, which cross them with a few files;
// internal/store tests the real folder bound.
const (
	testFolderLimit = 20
	testTreeBudget  = 50
)

// TestWorkbooksTreeCapNotes checks the notes the Workbooks tree shows when
// it lists less than the library holds: a workbook folder over the
// library's folder limit, and a library over the tree's entry budget.
// Controls sit just under each bound.
func TestWorkbooksTreeCapNotes(t *testing.T) {
	t.Run("folder", func(t *testing.T) {
		s, lib, _ := newLibraryShell(t, "SELECT 1")
		defer onMain(t, func() { objc.Msg(s.Window, "close") })

		// The defaults the app runs with, which the tests lower below.
		if got := lib.FolderLimit(); got != store.MaxFolderEntries {
			t.Errorf("a library's folder limit is %d, want store.MaxFolderEntries (%d)", got, store.MaxFolderEntries)
		}

		onMain(t, func() {
			if s.Workbooks.budget != maxTreeEntries {
				t.Errorf("the Workbooks budget is %d, want maxTreeEntries (%d)", s.Workbooks.budget, maxTreeEntries)
			}
		})

		lib.SetFolderLimit(testFolderLimit)
		big := fillWorkbook(t, lib, "big", testFolderLimit+1)
		fillWorkbook(t, lib, "edge", testFolderLimit)

		before := openQuery(t, s)

		onMain(t, func() {
			s.SelectSidebar(SidebarWorkbooks)
			s.Workbooks.rebuild()

			p := s.Workbooks
			if got := len(p.Queries("big")); got != testFolderLimit {
				t.Errorf("big lists %d queries, want %d", got, testFolderLimit)
			}

			if notes := p.Notes("big"); len(notes) != 1 || !strings.HasPrefix(notes[0], "Only 20 files") {
				t.Errorf("big notes = %q, want one cap note", notes)
			}

			if got := len(p.Queries("edge")); got != testFolderLimit {
				t.Errorf("edge lists %d queries, want %d", got, testFolderLimit)
			}

			if notes := p.Notes("edge"); len(notes) != 0 {
				t.Errorf("edge (at the cap) notes = %q, want none", notes)
			}

			if notes := p.Notes(""); len(notes) != 0 {
				t.Errorf("root notes = %q, want none", notes)
			}

			// Selecting the note opens nothing, and the helpers that walk
			// the tree take it in their stride. Expand big first since
			// non-active folders start collapsed by default.
			if bigID, ok := p.ID(big); ok {
				p.Outline.Expand(bigID, false)
			}

			id, ok := p.ids[big+"\x00note"]
			if !ok {
				t.Fatal("no note row for big")
			}

			p.Outline.Focus()
			p.Outline.Select(id)
			p.onSelect(id)
			_ = p.RootTitles()
			_ = p.Workbooks()

			// The note stands for its workbook: ⌘N creates the query
			// there, and its menu is the workbook's.
			if got := p.SelectedWorkbook(); got != "big" {
				t.Errorf("with the note selected, the workbook is %q, want big", got)
			}

			if items := p.menu(id); !slices.ContainsFunc(items, func(m appkit.MenuItem) bool { return m.Title == "New Query…" }) {
				t.Errorf("the note's menu lacks the workbook's New Query…: %d items", len(items))
			}
		})

		if got := openQuery(t, s); got != before {
			t.Errorf("selecting the note opened %s, want %s still open", got, before)
		}
	})

	// The tree stops reading workbooks once it has read its budget of
	// entries, queries or not, the library folder's own entries included;
	// "a…" workbooks sort before the shell's own "wb". Each case fills
	// a0…a3 with sql+txt files and a4 with sql+lastTxt (or lastSQL) files,
	// less the library folder's entries, so the cases sit at the budget
	// and one under it whatever else the folder holds.
	const share = testTreeBudget / 5

	for _, c := range []struct {
		name             string
		sql, txt         int
		lastSQL, lastTxt int
		want             string
	}{
		{name: "queries reach the budget", sql: share, lastSQL: share, want: "1 more folder is not listed"},
		{name: "queries under the budget", sql: share, lastSQL: share - 1},
		{name: "other files reach the budget", sql: 1, txt: share - 1, lastSQL: 1, lastTxt: share - 1, want: "1 more folder is not listed"},
		{name: "other files under the budget", sql: 1, txt: share - 1, lastSQL: 1, lastTxt: share - 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, lib, _ := newLibraryShell(t, "SELECT 1")
			defer onMain(t, func() { objc.Msg(s.Window, "close") })

			for i := range 4 {
				fillFolder(t, lib, fmt.Sprintf("a%d", i), c.sql, c.txt)
			}

			// The library folder's entries count against the budget: the
			// shell's own, a0…a3, and a4 itself.
			root, err := os.ReadDir(lib.Root)
			if err != nil {
				t.Fatal(err)
			}

			lastSQL, lastTxt := c.lastSQL, c.lastTxt
			if lastTxt > 0 {
				lastTxt -= len(root) + 1
			} else {
				lastSQL -= len(root) + 1
			}

			if lastSQL < 1 || lastTxt < 0 {
				t.Fatalf("the library folder holds %d entries, too many for a budget of %d", len(root)+1, testTreeBudget)
			}

			fillFolder(t, lib, "a4", lastSQL, lastTxt)

			onMain(t, func() {
				s.Workbooks.budget = testTreeBudget
				s.SelectSidebar(SidebarWorkbooks)
				s.Workbooks.rebuild()

				notes := s.Workbooks.Notes("")
				if c.want == "" && len(notes) != 0 || c.want != "" && (len(notes) != 1 || notes[0] != c.want) {
					t.Errorf("root notes = %q, want %q", notes, c.want)
				}

				if listed := len(s.Workbooks.Workbooks()); c.want == "" && listed != 6 || c.want != "" && listed != 5 {
					t.Errorf("%d workbooks listed", listed)
				}
			})
		})
	}
}

// TestWorkbooksTreeLibraryCapNote fills the library folder to just over
// its folder limit, and to exactly that as a control.
func TestWorkbooksTreeLibraryCapNote(t *testing.T) {
	const note = "Only 20 folders of the library are read"

	for _, c := range []struct {
		name  string
		extra int // entries past the cap
		want  bool
	}{
		{name: "over", extra: 1, want: true},
		{name: "at", extra: 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, lib, _ := newLibraryShell(t, "SELECT 1")
			defer onMain(t, func() { objc.Msg(s.Window, "close") })

			lib.SetFolderLimit(testFolderLimit)

			have, err := os.ReadDir(lib.Root)
			if err != nil {
				t.Fatal(err)
			}

			for i := range testFolderLimit - len(have) + c.extra {
				if err := os.Mkdir(filepath.Join(lib.Root, fmt.Sprintf("w%05d", i)), 0o755); err != nil {
					t.Fatal(err)
				}
			}

			onMain(t, func() {
				s.SelectSidebar(SidebarWorkbooks)
				s.Workbooks.rebuild()

				notes := s.Workbooks.Notes("")
				if got := slices.Contains(notes, note); got != c.want {
					t.Errorf("root notes = %q, want the library note %v", notes, c.want)
				}
			})
		})
	}
}

// The Move to Trash confirmation counts the queries of a workbook, or
// gives the bound the listing was cut at: the app's own, or a lowered one.
func TestTrashWorkbookDetail(t *testing.T) {
	for _, c := range []struct {
		queries, limit int
		truncated      bool
		want           string
	}{
		{1_234, store.MaxFolderEntries, false, "1,234 queries go with it. You can restore it from the Trash."},
		{store.MaxFolderEntries, store.MaxFolderEntries, true, "More than 5,000 files go with it. You can restore it from the Trash."},
		{testFolderLimit, testFolderLimit, true, "More than 20 files go with it. You can restore it from the Trash."},
	} {
		ls := store.Listing{Queries: make([]store.Query, c.queries), Truncated: c.truncated, Limit: c.limit}
		if got := trashWorkbookDetail(ls); got != c.want {
			t.Errorf("trashWorkbookDetail(%d queries, truncated %v, limit %d) = %q, want %q", c.queries, c.truncated, c.limit, got, c.want)
		}
	}
}
