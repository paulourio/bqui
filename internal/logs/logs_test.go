package logs

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// keepDefault restores the default logger and os.Stderr after a test
// that calls setup.
func keepDefault(t *testing.T) {
	t.Helper()

	logger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(logger) })
}

func read(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

// TestSetupSplitsFileAndTerminal: the file keeps every level with its
// source and multi-line values as blocks; the terminal shows warnings
// and errors only, with a line count in place of the block.
func TestSetupSplitsFileAndTerminal(t *testing.T) {
	keepDefault(t)

	dir := t.TempDir()
	term := filepath.Join(t.TempDir(), "stderr")

	stderr, err := os.Create(term)
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()

	closeFn, err := setup(dir, false, stderr)
	if err != nil {
		t.Fatal(err)
	}

	log := slog.Default()
	log.Debug("debug record")
	log.Info("info record")
	log.Warn("warn record", "stacks", "goroutine 1 [running]:\nmain.main()\n\tmain.go:3\n")
	log.With("window", 2).WithGroup("grid").Error("error record", "rows", 7)
	closeFn()

	file := read(t, filepath.Join(dir, logName))
	for _, want := range []string{
		"level=DEBUG source=logs/logs_test.go:",
		`msg="debug record"`,
		`msg="info record"`,
		`stacks="(3 lines below)"` + "\n\t[stacks]\n\tgoroutine 1 [running]:\n\tmain.main()\n\t\tmain.go:3\n",
		`msg="error record" window=2 grid.rows=7`,
		`msg="bqui exiting"`,
	} {
		if !strings.Contains(file, want) {
			t.Errorf("file lacks %q:\n%s", want, file)
		}
	}

	shown := read(t, term)
	for _, want := range []string{`msg="warn record" stacks="(3 lines in bqui.log)"`, `msg="error record"`} {
		if !strings.Contains(shown, want) {
			t.Errorf("terminal lacks %q:\n%s", want, shown)
		}
	}

	for _, unwanted := range []string{"debug record", "info record", "goroutine 1", "source=", "bqui started"} {
		if strings.Contains(shown, unwanted) {
			t.Errorf("terminal shows %q:\n%s", unwanted, shown)
		}
	}

	if !strings.HasPrefix(shown, "time=") || shown[len("time=")+2] != ':' {
		t.Errorf("terminal time is not the time of day: %q", shown)
	}
}

// TestSetupVerboseTerminal is the control: verbose mode shows every
// level on the terminal too.
func TestSetupVerboseTerminal(t *testing.T) {
	keepDefault(t)

	term := filepath.Join(t.TempDir(), "stderr")

	stderr, err := os.Create(term)
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()

	closeFn, err := setup(t.TempDir(), true, stderr)
	if err != nil {
		t.Fatal(err)
	}

	slog.Default().Debug("debug record")
	closeFn()

	if shown := read(t, term); !strings.Contains(shown, "debug record") || !strings.Contains(shown, "bqui started") {
		t.Errorf("verbose terminal = %q", shown)
	}
}

// TestLogAfterClose: records after close neither reopen the file nor
// fail the caller.
func TestLogAfterClose(t *testing.T) {
	keepDefault(t)

	dir := t.TempDir()

	stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()

	closeFn, err := setup(dir, false, stderr)
	if err != nil {
		t.Fatal(err)
	}

	closeFn()
	slog.Default().Error("late record")

	if strings.Contains(read(t, filepath.Join(dir, logName)), "late record") {
		t.Error("a record after close reached the file")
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

	if _, err := Setup(dir, false); err != nil {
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
