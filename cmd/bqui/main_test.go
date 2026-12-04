package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGUIPathStore(t *testing.T) {
	t.Parallel()

	var store guiPathStore

	want := "/opt/custom/bin:/usr/bin"
	store.Set(want)

	if got := store.Get(); got != want {
		t.Fatalf("Get() = %q, want %q", got, want)
	}
}

func TestEnvWithPath(t *testing.T) {
	t.Parallel()

	base := []string{"HOME=/tmp/home", "PATH=/usr/bin", "SHELL=/bin/zsh"}
	got := envWithPath(base, "/opt/homebrew/bin:/usr/bin")

	if base[1] != "PATH=/usr/bin" {
		t.Fatalf("base slice mutated: %v", base)
	}

	if want := []string{"HOME=/tmp/home", "PATH=/opt/homebrew/bin:/usr/bin", "SHELL=/bin/zsh"}; !slices.Equal(got, want) {
		t.Fatalf("envWithPath = %v, want %v", got, want)
	}

	appended := envWithPath([]string{"HOME=/tmp/home"}, "/custom/bin")
	if want := []string{"HOME=/tmp/home", "PATH=/custom/bin"}; !slices.Equal(appended, want) {
		t.Fatalf("envWithPath(append) = %v, want %v", appended, want)
	}
}

func TestLookPathIn(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	bin := filepath.Join(dir, "mytool")

	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	got, ok := lookPathIn("/nonexistent:"+dir, "mytool")
	if !ok || got != bin {
		t.Fatalf("lookPathIn = (%q, %v), want (%q, true)", got, ok, bin)
	}

	if _, ok := lookPathIn(dir, "missing"); ok {
		t.Fatal("lookPathIn unexpectedly found missing binary")
	}
}

func TestRunBoundedCmdLimitsStdout(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Emit more than 32 KiB; the reader must cap at maxShellPathBytes without
	// allocating unbounded memory or hanging.
	out, _ := runBoundedCmd(ctx, nil,
		"/bin/sh", "-c", "dd if=/dev/zero bs=1024 count=128 2>/dev/null | tr '\\0' 'a'")
	if len(out) != maxShellPathBytes {
		t.Fatalf("len(out) = %d, want %d", len(out), maxShellPathBytes)
	}
}

func TestProbeLoginShellPath(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := probeLoginShellPath(ctx, ""); err == nil {
		t.Fatal("probeLoginShellPath with empty shell succeeded")
	}

	out, err := probeLoginShellPath(ctx, "/bin/sh")
	if err != nil {
		t.Fatalf("probeLoginShellPath(/bin/sh) error: %v", err)
	}

	if out == "" {
		t.Fatal("probeLoginShellPath(/bin/sh) returned empty PATH")
	}

	_, _ = currentLoginShellPath(ctx)
}

func TestRunBoundedCmdWaitDelayOnInheritedStdout(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	// Background sleep inherits stdout and keeps it open; WaitDelay must let
	// runBoundedCmd return promptly once the parent shell exits.
	out, err := runBoundedCmd(ctx, nil,
		"/bin/sh", "-c", `printf '/custom/bin:/usr/bin'; (sleep 10) >/dev/null 2>&1 & (sleep 10) &`)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("runBoundedCmd returned error: %v", err)
	}

	if got := strings.TrimSpace(string(out)); got != "/custom/bin:/usr/bin" {
		t.Fatalf("out = %q, want %q", got, "/custom/bin:/usr/bin")
	}

	if elapsed > 2*time.Second {
		t.Fatalf("WaitDelay did not bound inherited stdout drain: took %v", elapsed)
	}
}

func TestTokenProviderWithPathInjectsCmdEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh required")
	}

	dir := t.TempDir()
	gcloud := filepath.Join(dir, "gcloud")
	script := "#!/bin/sh\nif [ \"$1\" = \"auth\" ] && [ \"$2\" = \"print-access-token\" ]; then\n  printf 'tok:%s\\n' \"$PATH\"\nfi\n"

	if err := os.WriteFile(gcloud, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	var store guiPathStore
	store.Set(dir + ":/usr/bin:/bin")

	base := func(context.Context) (string, error) {
		return "", errors.Join(errors.New("gcloud print-access-token failed"), exec.ErrNotFound)
	}

	tp := tokenProviderWithPath(base, store.Get)
	tok, err := tp(context.Background())
	if err != nil {
		t.Fatalf("tokenProviderWithPath error: %v", err)
	}

	if want := "tok:" + dir + ":/usr/bin:/bin"; tok != want {
		t.Fatalf("token = %q, want %q", tok, want)
	}
}

func TestSpillDirSmokeIsolationAndBound(t *testing.T) {
	t.Parallel()

	smokeRoot := t.TempDir()
	dir := spillDir(smokeRoot)

	wantDir := filepath.Join(smokeRoot, "spills")
	if dir != wantDir {
		t.Fatalf("spillDir(%q) = %q, want %q", smokeRoot, dir, wantDir)
	}

	// Create 5 stale spills and 1 fresh spill, then clean with maxEntries=3
	// so the bound leaves at least 2 stale entries + the fresh entry.
	oldTime := time.Now().Add(-48 * time.Hour)
	for i := range 5 {
		p := filepath.Join(dir, "stale-"+strconv.Itoa(i)+".spill")
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	fresh := filepath.Join(dir, "fresh.spill")
	if err := os.WriteFile(fresh, []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}

	cleanStaleSpills(dir, staleSpill, 3)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) < 3 || len(entries) > 4 {
		t.Fatalf("bounded clean left %d entries, want 3..4", len(entries))
	}

	if _, serr := os.Stat(fresh); serr != nil {
		t.Fatalf("fresh spill removed unexpectedly: %v", serr)
	}

	// Unbounded relative to remaining count removes the rest of the stale spills.
	cleanStaleSpills(dir, staleSpill, maxSpillCleanEntries)

	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 1 || entries[0].Name() != "fresh.spill" {
		t.Fatalf("remaining entries = %d, want only fresh.spill", len(entries))
	}
}

func TestPathRefreshGateLifecycle(t *testing.T) {
	t.Parallel()

	// Before launch: update must not dispatch.
	var g pathRefreshGate
	dispatched := 0
	refreshed := 0
	g.onPathUpdated()
	if dispatched != 0 || refreshed != 0 {
		t.Fatalf("unexpected callbacks before launch: dispatched=%d refreshed=%d", dispatched, refreshed)
	}

	// After launch, before terminate: update dispatches and runs refresh.
	g.markLaunched(func(fn func()) {
		dispatched++
		fn()
	}, func() {
		refreshed++
	})
	g.onPathUpdated()
	if dispatched != 1 || refreshed != 1 {
		t.Fatalf("after launch: dispatched=%d refreshed=%d, want 1, 1", dispatched, refreshed)
	}

	// Queued before terminate, executed after terminate: refresh is skipped.
	var queued func()
	g.markLaunched(func(fn func()) {
		dispatched++
		queued = fn
	}, func() {
		refreshed++
	})
	g.onPathUpdated()
	g.markTerminating()
	if queued == nil {
		t.Fatal("expected queued dispatch closure")
	}
	queued()
	if refreshed != 1 {
		t.Fatalf("refresh ran after markTerminating: refreshed=%d, want 1", refreshed)
	}

	// Update after terminate: does not dispatch at all.
	g.onPathUpdated()
	if dispatched != 2 || refreshed != 1 {
		t.Fatalf("after terminate: dispatched=%d refreshed=%d, want 2, 1", dispatched, refreshed)
	}
}
