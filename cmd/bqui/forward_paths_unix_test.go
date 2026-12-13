//go:build unix

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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

	// A path with a control character is refused, not dropped for a new window.
	nlDir := filepath.Join(cwd, "line1\nline2")
	if err := os.MkdirAll(nlDir, 0o700); err != nil {
		t.Fatal(err)
	}

	nlFile := filepath.Join(nlDir, "q.sql")
	if err := os.WriteFile(nlFile, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{nlFile, "a\tb.sql", "x\x7f"} {
		cmds, err := forwardCommands(bad, []string{bad}, nil)
		if err == nil || !strings.Contains(err.Error(), "control character") {
			t.Errorf("forwardCommands(%q) = %q, %v; want a control-character error", bad, cmds, err)
		}
	}

	// Control: a path without a control character forwards.
	cmds, err := forwardCommands("", []string{custom}, []string{".sqlx"})
	if err != nil || !slices.Equal(cmds, []string{instance.CommandOpenPrefix + custom}) {
		t.Errorf("forwardCommands(report.sqlx) = %q, %v", cmds, err)
	}
}
