//go:build darwin

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// TestComposeStatusResolvesQueryOffMain: a Compose status for a query that
// is not open, bound or remembered takes the quick paths only on the main
// thread (under 10 ms with 3000 queries in the library) and shows "another
// query"; the library lookup runs in the background and then names the
// query. An unknown key keeps "another query".
func TestComposeStatusResolvesQueryOffMain(t *testing.T) {
	s := composeDocShell(t, 3000)

	status := func(doc string) (time.Duration, string) {
		var (
			took time.Duration
			text string
		)

		onMain(t, func() {
			start := time.Now()
			s.onComposeStatus(doc, "ready", "")
			took = time.Since(start)
			text = s.Bar.Message().Text
		})

		return took, text
	}

	waitText := func(want string) string {
		var text string

		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			onMain(t, func() { text = s.Bar.Message().Text })

			if text == want {
				break
			}
		}

		return text
	}

	took, text := status("doc-2999") // the walk's last file
	if took > 10*time.Millisecond || text != "Compose ready in another query" {
		t.Fatalf("on main: %v, %q", took, text)
	}

	if got := waitText("Compose ready in q2999"); got != "Compose ready in q2999" {
		t.Fatalf("after the background lookup: %q", got)
	}

	// The answer is remembered: the next status names it at once.
	if took, text = status("doc-2999"); took > 10*time.Millisecond || text != "Compose ready in q2999" {
		t.Fatalf("remembered: %v, %q", took, text)
	}

	took, text = status("doc-unknown")
	if took > 10*time.Millisecond || !strings.HasSuffix(text, "another query") {
		t.Fatalf("unknown key: %v, %q", took, text)
	}

	time.Sleep(500 * time.Millisecond)

	if got := waitText("Compose ready in another query"); got != "Compose ready in another query" {
		t.Fatalf("unknown key after the lookup: %q", got)
	}
}

// composeDocShell opens a window on a library of queries q0000.sql ...,
// each with the id doc-NNNN in its header, and closes it at the end.
func composeDocShell(t *testing.T, queries int) *Shell {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "lib")
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	for i := range queries {
		body := fmt.Sprintf("/* bqui\nid = \"doc-%04d\"\n*/\nSELECT %d;\n", i, i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("q%04d.sql", i)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	lib, err := store.OpenFolder(dir)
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

	var s *Shell

	onMain(t, func() {
		var serr error

		s, serr = NewShell(Options{
			Deterministic: true, Backend: &app.FakeBackend{}, Queries: &stubQueryBackend{}, Jobs: &app.FakeBackend{},
			SpillDir: t.TempDir(), Workspace: ws,
		})
		if serr != nil {
			t.Errorf("NewShell: %v", serr)
		}
	})

	if s == nil {
		t.Fatal("shell not created")
	}

	t.Cleanup(func() { onMain(t, func() { objc.Msg(s.Window, "close") }) })

	return s
}

// TestComposeStatusLateNameKeepsNewerMessage: when another message is
// posted while the query's name is looked up, the late name does not
// replace it. Control: TestComposeStatusResolvesQueryOffMain, where the
// late name replaces "another query".
func TestComposeStatusLateNameKeepsNewerMessage(t *testing.T) {
	s := composeDocShell(t, 3000)

	onMain(t, func() {
		s.onComposeStatus("doc-2999", "ready", "")
		s.Bar.Post(app.NewStatus(app.StatusInfo, "newer message"))
	})

	// The lookup ends by remembering the query, in the same main-thread
	// step that would post the late name.
	resolved := false

	for deadline := time.Now().Add(10 * time.Second); !resolved && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		onMain(t, func() {
			resolved = slices.ContainsFunc(s.composeDocs, func(d composeDoc) bool { return d.key == "doc-2999" })
		})
	}

	if !resolved {
		t.Fatal("the lookup never finished")
	}

	var text string

	onMain(t, func() { text = s.Bar.Message().Text })

	if text != "newer message" {
		t.Fatalf("status line = %q, want the newer message", text)
	}
}
