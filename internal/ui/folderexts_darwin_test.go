//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// Editing [ui.folders] extensions in the user file changes what an open
// window's Folders tree lists once the settings are reread, as coming to
// the front does, and the launch read already uses the file's list.
func TestFolderExtensionsFollowUserFile(t *testing.T) {
	repo := t.TempDir()
	for rel, body := range map[string]string{
		".git/HEAD": "ref", "a.sql": "SELECT 1\n", "b.bql": "SELECT 2\n", "sqlx/c.sqlx": "SELECT 3\n",
	} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	lib, err := store.OpenFolder(repo)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, QueriesDir: lib.Root, Library: lib})
	if err != nil {
		t.Fatal(err)
	}

	config := userFileLoader(t)
	writeUser := func(toml string) {
		t.Helper()

		path := config.UserConfigPath()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeUser("[ui.folders]\nextensions = [\".sql\", \".sqlx\"]\n")

	var s *Shell
	onMain(t, func() {
		var serr error
		s, serr = NewShell(Options{
			Deterministic: true, Backend: &app.FakeBackend{}, Queries: &stubQueryBackend{}, Jobs: &app.FakeBackend{},
			SpillDir: t.TempDir(), Workspace: ws, Config: config,
		})
		if serr != nil {
			t.Errorf("NewShell: %v", serr)
		}
	})
	if s == nil {
		t.Fatal("shell not created")
	}
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	treeNames := func() []string {
		var out []string

		onMain(t, func() {
			s.Workbooks.tree.WalkQueries(func(q store.Query) bool {
				out = append(out, filepath.Base(q.Path))

				return true
			})
		})
		slices.Sort(out)

		return out
	}

	waitTree := func(want ...string) {
		t.Helper()

		var got []string
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if got = treeNames(); slices.Equal(got, want) {
				return
			}
		}

		t.Fatalf("tree = %v, want %v", got, want)
	}

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
	})
	waitTree("a.sql", "c.sqlx")

	writeUser("[ui.folders]\nextensions = [\".bql\"]\n")
	onMain(t, func() { s.ApplyUserSettings() })
	waitTree("b.bql")

	// An invalid list gives the default, as any invalid [ui] value does.
	writeUser("[ui.folders]\nextensions = []\n")
	onMain(t, func() { s.ApplyUserSettings() })
	waitTree("a.sql", "b.bql")

	if got := lib.QueryExts(); !slices.Equal(got, store.DefaultQueryExts()) {
		t.Errorf("an invalid list left the library with %v", got)
	}
}
