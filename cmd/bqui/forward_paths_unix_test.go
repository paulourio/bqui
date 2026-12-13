//go:build unix

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/instance"
	"github.com/paulourio/bqui/internal/store"
)

func TestForwardResolvesHomeExtensionsAndControlCharacters(t *testing.T) {
	home := store.CanonicalPath(t.TempDir())
	t.Setenv("HOME", home)

	cwd := store.CanonicalPath(t.TempDir())
	t.Chdir(cwd)

	// A bare "~" is the home folder, "~/x" a path under it.
	if got := resolveForwardTarget("~", nil); got != home {
		t.Errorf("resolveForwardTarget(~) = %q, want %q", got, home)
	}

	spaced := filepath.Join(home, "Q4 Revenue ")
	if err := os.MkdirAll(spaced, 0o700); err != nil {
		t.Fatal(err)
	}

	if got := resolveForwardTarget("~/Q4 Revenue ", nil); got != spaced {
		t.Errorf("resolveForwardTarget(~/Q4 Revenue ) = %q, want %q (trailing space kept)", got, spaced)
	}

	// A relative file in the working directory with a configured
	// extension is that file, not a library name.
	custom := filepath.Join(cwd, "report.sqlx")
	if err := os.WriteFile(custom, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := resolveForwardTarget("report.sqlx", []string{".sqlx"}); got != custom {
		t.Errorf("resolveForwardTarget(report.sqlx, [.sqlx]) = %q, want %q", got, custom)
	}

	// A missing file with the extension, in any case, is no library name.
	// (Not report.SQLX: macOS file systems ignore case, so it exists.)
	if got := resolveForwardTarget("missing.SQLX", []string{".sqlx"}); got != "" {
		t.Errorf("resolveForwardTarget(missing.SQLX, [.sqlx]) = %q, want \"\"", got)
	}

	// Control: without the configured extension the name reads as a library.
	if got := resolveForwardTarget("report.sqlx", nil); got == custom {
		t.Errorf("resolveForwardTarget(report.sqlx, nil) = %q, want a library path", got)
	}

	// A path with a line break cannot travel in the protocol: it is listed
	// as refused (the first instance opens it itself) and the rest forward.
	nlDir := filepath.Join(cwd, "line1\nline2")
	if err := os.MkdirAll(nlDir, 0o700); err != nil {
		t.Fatal(err)
	}

	nlFile := filepath.Join(nlDir, "q.sql")
	if err := os.WriteFile(nlFile, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmds, refused := forwardCommands(nlFile, []string{nlFile, custom}, []string{".sqlx"})
	if !slices.Equal(cmds, []string{instance.CommandOpenPrefix + custom}) || !slices.Equal(refused, []string{nlFile}) {
		t.Errorf("forwardCommands(newline path, report.sqlx) = %q, refused %q", cmds, refused)
	}

	if nl, nlRefused := forwardCommands(nlFile, []string{nlFile}, nil); !slices.Equal(nl, []string{instance.CommandNewWindow}) || len(nlRefused) != 1 {
		t.Errorf("forwardCommands(newline path) = %q, refused %q", nl, nlRefused)
	}

	// A tab is legal in a macOS name and survives the protocol: forwarded.
	tabDir := filepath.Join(cwd, "Q4\tRevenue")
	if err := os.MkdirAll(tabDir, 0o700); err != nil {
		t.Fatal(err)
	}

	tabFile := filepath.Join(tabDir, "q.sql")
	if err := os.WriteFile(tabFile, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmds, refused = forwardCommands("", []string{tabFile}, nil)
	if len(refused) != 0 || len(cmds) != 1 {
		t.Fatalf("forwardCommands(tab path) = %q, refused %q", cmds, refused)
	}

	if got, ok := instance.ParseOpenCommand(cmds[0]); !ok || got != tabFile {
		t.Errorf("tab path through the protocol = %q, %v; want %q", got, ok, tabFile)
	}
}
