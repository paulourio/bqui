package logs

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSetupRotatesAndLogs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logName)

	// An oversized log and existing rotations shift by one.
	if err := os.WriteFile(path, make([]byte, maxSize), 0o600); err != nil {
		t.Fatal(err)
	}

	_ = os.WriteFile(path+".1", []byte("old1"), 0o600)

	stderr, logger := os.Stderr, slog.Default()
	t.Cleanup(func() { os.Stderr = stderr; slog.SetDefault(logger) })

	closeFn, err := Setup(dir, slog.LevelInfo)
	if err != nil {
		t.Fatal(err)
	}

	slog.Default().Info("hello from test")
	fmt.Fprintln(os.Stderr, "stderr line") // go test's stderr is not a terminal here or is; either way it must not fail
	closeFn()

	if b, _ := os.ReadFile(path + ".2"); string(b) != "old1" {
		t.Errorf(".2 = %q", b)
	}

	if info, err := os.Stat(path + ".1"); err != nil || info.Size() != maxSize {
		t.Errorf(".1 = %v %v", info, err)
	}

	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "bqui started") || !strings.Contains(string(b), "hello from test") {
		t.Errorf("log = %q", b)
	}

	if _, err := os.Stat(filepath.Join(dir, crashName)); err != nil {
		t.Errorf("crash log: %v", err)
	}
}

// finderChild is the environment variable that turns the test binary
// into a launch of the app (see TestMain).
const finderChild = "BQUI_LOGS_TEST_CHILD"

func TestMain(m *testing.M) {
	if os.Getenv(finderChild) != "" {
		runChild()

		return
	}

	os.Exit(m.Run())
}

// runChild sets up the log as the app does, with whatever stderr the
// parent gave it, writes to fd 2 as native code would, and panics.
func runChild() {
	dir, err := os.Getwd() // the parent runs it in the log folder
	if err != nil {
		os.Exit(3)
	}

	if _, err := Setup(dir, slog.LevelInfo); err != nil {
		os.Exit(3)
	}

	slog.Default().Info("child running")

	_, _ = os.NewFile(2, "fd2").WriteString("native line on fd 2\n")

	go func() { panic("boom from a goroutine") }()

	time.Sleep(10 * time.Second)
	os.Exit(0)
}

// TestFinderStderrIsKept launches a child with stderr on /dev/null, as
// Finder does, that panics in a goroutine: its record, a line written
// to fd 2 and the panic trace must all land in bqui.log, in order, and
// the trace in crash.log.
func TestFinderStderrIsKept(t *testing.T) {
	dir := t.TempDir()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// The child runs in dir, so a relative os.Args[0] (./logs.test on
	// the test Mac) would not find it.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(ctx, exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), finderChild+"=1")
	cmd.Dir = dir
	// Stdin, Stdout and Stderr stay nil: /dev/null, as for a Finder launch.
	if err := cmd.Run(); err == nil {
		t.Fatal("the panicking child exited cleanly")
	}

	crash, _ := os.ReadFile(filepath.Join(dir, crashName))
	if !strings.HasPrefix(string(crash), "panic: boom from a goroutine") {
		t.Errorf("crash.log = %q", crash)
	}

	b, _ := os.ReadFile(filepath.Join(dir, logName))
	log := string(b)

	running := strings.Index(log, "child running")
	native := strings.Index(log, "native line on fd 2")
	panicked := strings.Index(log, "panic: boom from a goroutine")

	if running < 0 || native < running || panicked < native {
		t.Errorf("bqui.log lacks the record, the fd 2 line or the trace, in that order:\n%s", log)
	}
}
