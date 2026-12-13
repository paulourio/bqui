//go:build unix

package main

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/instance"
	"github.com/paulourio/bqui/internal/store"
)

func TestResolveForwardTarget(t *testing.T) {
	dir := t.TempDir()
	// Canonicalize dir so macOS /var -> /private/var symlinks match CanonicalPath.
	dir = store.CanonicalPath(dir)

	spacedDir := filepath.Join(dir, "Q4 Revenue ")
	if err := os.MkdirAll(spacedDir, 0o700); err != nil {
		t.Fatal(err)
	}

	spacedFile := filepath.Join(spacedDir, "report.sql")
	if err := os.WriteFile(spacedFile, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Chdir(dir)

	// Existing relative folder with significant trailing space keeps its space.
	if got := resolveForwardTarget("Q4 Revenue ", nil); got != spacedDir {
		t.Errorf("resolveForwardTarget(relative spaced dir) = %q, want %q", got, spacedDir)
	}

	// Existing absolute path with significant trailing space keeps its space.
	if got := resolveForwardTarget(spacedDir, nil); got != spacedDir {
		t.Errorf("resolveForwardTarget(abs spaced dir) = %q, want %q", got, spacedDir)
	}

	// Existing file with trailing space in its extension/name? Create "note.sql " or "spaced dir/report.sql".
	if got := resolveForwardTarget(spacedFile, nil); got != spacedFile {
		t.Errorf("resolveForwardTarget(spacedFile) = %q, want %q", got, spacedFile)
	}

	// Bare non-existent query filenames must be rejected rather than falling through to libraries/.
	for _, bad := range []string{"typo.sql", "MISSING.SQL", "draft.bql", "   ", ""} {
		if got := resolveForwardTarget(bad, nil); got != "" {
			t.Errorf("resolveForwardTarget(%q) = %q, want \"\"", bad, got)
		}
	}

	// Named library continues to resolve under DefaultLibrariesDir.
	libsDir, err := store.DefaultLibrariesDir()
	if err == nil {
		wantLib := filepath.Join(libsDir, "default")
		if got := resolveForwardTarget("default", nil); got != wantLib {
			t.Errorf("resolveForwardTarget(\"default\") = %q, want %q", got, wantLib)
		}
	}
}

func TestForwardCommandsAndMultiFileIPC(t *testing.T) {
	dir := store.CanonicalPath(t.TempDir())
	spacedDir := filepath.Join(dir, "Q4 Revenue ")
	if err := os.MkdirAll(spacedDir, 0o700); err != nil {
		t.Fatal(err)
	}

	f1 := filepath.Join(dir, "a.sql")
	f2 := filepath.Join(spacedDir, "b.sql")
	for _, p := range []string{f1, f2} {
		if err := os.WriteFile(p, []byte("SELECT 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cmds, refused := forwardCommands(f1, []string{f1, "typo.sql", f2, spacedDir}, nil)
	if len(refused) != 0 {
		t.Fatalf("refused %q", refused)
	}
	wantCmds := []string{
		instance.CommandOpenPrefix + f1,
		instance.CommandOpenPrefix + f2,
		instance.CommandOpenPrefix + spacedDir,
	}
	if !slices.Equal(cmds, wantCmds) {
		t.Fatalf("forwardCommands = %q, want %q", cmds, wantCmds)
	}

	// Only bare non-existent .sql -> falls back to CommandNewWindow (never libraries/typo.sql).
	if got, refused := forwardCommands("typo.sql", []string{"typo.sql"}, nil); len(refused) != 0 || !slices.Equal(got, []string{instance.CommandNewWindow}) {
		t.Fatalf("forwardCommands(typo.sql) = %q, want [%s]", got, instance.CommandNewWindow)
	}

	// Verify end-to-end atomic multi-file forwarding over instance.Acquire + Serve.
	sockDir := t.TempDir()
	primary, fwd, err := instance.Acquire(instance.Options{Dir: sockDir, Key: "app"})
	if err != nil || fwd || primary == nil {
		t.Fatalf("primary Acquire: inst=%v fwd=%v err=%v", primary, fwd, err)
	}
	t.Cleanup(func() { _ = primary.Close() })

	var (
		mu       sync.Mutex
		received []string
	)
	primary.Serve(func(cmd string) error {
		mu.Lock()
		received = append(received, cmd)
		mu.Unlock()
		return nil
	})

	sec, fwd, err := instance.Acquire(instance.Options{
		Dir:         sockDir,
		Key:         "app",
		Commands:    cmds,
		DialTimeout: time.Second,
		IOTimeout:   time.Second,
	})
	if err != nil || !fwd || sec != nil {
		t.Fatalf("secondary Acquire: inst=%v fwd=%v err=%v", sec, fwd, err)
	}

	mu.Lock()
	got := slices.Clone(received)
	mu.Unlock()

	if !slices.Equal(got, wantCmds) {
		t.Fatalf("primary received %q, want %q", got, wantCmds)
	}
}
