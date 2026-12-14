package logs

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

	closeFn, err := setup(dir, Options{}, stderr)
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
	if strings.Contains(file, "debug record") {
		t.Errorf("file has a debug record without --verbose:\n%s", file)
	}

	for _, want := range []string{
		"level=INFO source=logs/logs_test.go:",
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

	closeFn, err := setup(t.TempDir(), Options{Verbose: true}, stderr)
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

	closeFn, err := setup(dir, Options{}, stderr)
	if err != nil {
		t.Fatal(err)
	}

	closeFn()
	slog.Default().Error("late record")

	if strings.Contains(read(t, filepath.Join(dir, logName)), "late record") {
		t.Error("a record after close reached the file")
	}
}

// childBuild is the build the child launches describe; childHeader is
// how crash.log starts for them.
var childBuild = []slog.Attr{slog.String("version", "test-1.2.3"), slog.String("commit", "abc123def456")}

const childHeader = "bqui build: version=test-1.2.3 commit=abc123def456 pid="

// crashChild is the environment variable that turns the test binary
// into a launch of the app (see TestMain).
const crashChild = "BQUI_LOGS_TEST_CHILD"

func TestMain(m *testing.M) {
	if mode := os.Getenv(crashChild); mode != "" {
		runChild(mode)

		return
	}

	os.Exit(m.Run())
}

// runChild sets up the log as the app does, with whatever stderr the
// parent gave it, then exits cleanly or panics.
func runChild(mode string) {
	dir, err := os.Getwd() // the parent runs it in the log folder
	if err != nil {
		os.Exit(3)
	}

	if _, err := Setup(dir, Options{Build: childBuild}); err != nil {
		os.Exit(3)
	}

	slog.Default().Info("child running", "mode", mode)

	if mode == "panic" {
		// What native code writes to stderr goes to fd 2.
		_, _ = os.NewFile(2, "fd2").WriteString("native line on fd 2\n")

		go func() { panic("boom from a goroutine") }()

		time.Sleep(10 * time.Second)
	}

	os.Exit(0)
}

func launch(t *testing.T, dir, mode string) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// The child runs in dir, so a relative os.Args[0] (./logs.test on
	// the test Mac) would not find it.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(ctx, exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), crashChild+"="+mode)
	cmd.Dir = dir
	// Stdin, Stdout and Stderr stay nil: /dev/null, as for a Finder launch.
	return cmd.Run()
}

// TestCrashIsKept launches a child with stderr on /dev/null that panics
// in a goroutine: the trace must land in crash.log and, through fd 2,
// in bqui.log after the child's last record. The next launch archives
// the report and names it in the log.
func TestCrashIsKept(t *testing.T) {
	dir := t.TempDir()

	if err := launch(t, dir, "panic"); err == nil {
		t.Fatal("the panicking child exited cleanly")
	}

	crash := read(t, filepath.Join(dir, crashName))
	if !strings.HasPrefix(crash, childHeader) || !strings.Contains(crash, "\npanic: boom from a goroutine") || !strings.Contains(crash, "goroutine ") {
		t.Fatalf("crash.log = %q", crash)
	}

	log := read(t, filepath.Join(dir, logName))

	running := strings.Index(log, "child running")
	native := strings.Index(log, "native line on fd 2")
	panicked := strings.Index(log, "panic: boom from a goroutine")

	if running < 0 || native < running || panicked < native {
		t.Fatalf("bqui.log lacks the record, the fd 2 line or the trace, in that order:\n%s", log)
	}

	if !regexp.MustCompile(`msg="bqui started" pid=[0-9]+ verbose=false version=test-1.2.3 commit=abc123def456\n`).MatchString(log) {
		t.Errorf("the first record does not name the build:\n%s", log)
	}

	if err := launch(t, dir, "clean"); err != nil {
		t.Fatalf("clean launch: %v", err)
	}

	if b := read(t, filepath.Join(dir, crashName)); !strings.HasPrefix(b, childHeader) || strings.Count(b, "\n") != 1 {
		t.Errorf("crash.log is not just the new header: %q", b)
	}

	archived, _ := filepath.Glob(filepath.Join(dir, crashPrefix+"*"+crashSuffix))
	if len(archived) != 1 || !strings.Contains(read(t, archived[0]), "\npanic: boom") {
		t.Fatalf("archived reports = %v", archived)
	}

	log = read(t, filepath.Join(dir, logName))
	// The child names the report by its resolved path (/private/var/…
	// on macOS for /var/…): compare the file name.
	announced := regexp.MustCompile(`msg="the previous run crashed" report=\S+/` + regexp.QuoteMeta(filepath.Base(archived[0])) +
		` first_line="panic: boom from a goroutine" build="version=test-1.2.3 commit=abc123def456 pid=[0-9]+ started=[^"]+"`)
	if !announced.MatchString(log) {
		t.Errorf("the next launch did not announce the crash:\n%s", log)
	}

	// A third launch has nothing new to report.
	if err := launch(t, dir, "clean"); err != nil {
		t.Fatal(err)
	}

	if n := strings.Count(read(t, filepath.Join(dir, logName)), "the previous run crashed"); n != 1 {
		t.Errorf("crash announced %d times", n)
	}
}

func TestRotatingFileCountsExternalWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bqui.log")

	var reopened int

	rf, err := openRotating(path, 64, 2, func(*os.File) { reopened++ })
	if err != nil {
		t.Fatal(err)
	}
	defer rf.Close()

	// Simulate native C/AppKit writing directly to redirected fd 2.
	ext, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := ext.WriteString(strings.Repeat("native", 12) + "\n"); err != nil {
		_ = ext.Close()
		t.Fatal(err)
	}

	_ = ext.Close()

	// Next Go write must Stat(), observe size > 64, and rotate before writing.
	if _, err := rf.Write([]byte("go-after\n")); err != nil {
		t.Fatal(err)
	}

	if reopened != 2 {
		t.Errorf("reopened count = %d, want 2 (initial + rotated)", reopened)
	}

	if got := read(t, path); got != "go-after\n" {
		t.Errorf("active log = %q, want %q", got, "go-after\n")
	}

	if rotated := read(t, path+".1"); !strings.Contains(rotated, "nativenative") {
		t.Errorf("rotated log = %q, want native write", rotated)
	}
}

func TestHandlerDropsOversizedBuffer(t *testing.T) {
	var out bytes.Buffer

	h := newHandler(sink{out: &out, level: slog.LevelDebug, blocks: true})
	log := slog.New(h)

	// Log a 64 KiB block (exceeds maxRetainedBufCap = 16 KiB).
	log.Error("stall", "stack", strings.Repeat("goroutine 1\n", 6000))

	if capNow := h.sinks[0].state.buf.Cap(); capNow > maxRetainedBufCap {
		t.Errorf("retained buf cap = %d after large record, want <= %d", capNow, maxRetainedBufCap)
	}

	// Subsequent short record still formats cleanly into &st.buf.
	out.Reset()
	log.Info("after")

	if !strings.Contains(out.String(), "msg=after") {
		t.Errorf("post-reset output = %q, want msg=after", out.String())
	}
}

type logValuerTypedNilErr struct{}

func (logValuerTypedNilErr) LogValue() slog.Value {
	var e *os.PathError
	return slog.AnyValue(e)
}

func TestTypedNilLogValuerAndMultilineError(t *testing.T) {
	var out bytes.Buffer
	h := newHandler(sink{out: &out, level: slog.LevelDebug, blocks: true})
	log := slog.New(h)

	log.Info("lv", "err", logValuerTypedNilErr{})
	if !strings.Contains(out.String(), "msg=lv") {
		t.Errorf("missing log output: %q", out.String())
	}
}

// TestSetupMakesTheLogFolderPrivate: a folder an older bqui left 0750 ends
// 0700, as does a new one, since records carry SQL and prompts.
func TestSetupMakesTheLogFolderPrivate(t *testing.T) {
	for name, existing := range map[string]bool{"older folder": true, "new folder": false} {
		t.Run(name, func(t *testing.T) {
			keepDefault(t)

			dir := filepath.Join(t.TempDir(), "bqui")
			if existing {
				if err := os.Mkdir(dir, 0o750); err != nil {
					t.Fatal(err)
				}

				if err := os.Chmod(dir, 0o750); err != nil {
					t.Fatal(err)
				}
			}

			stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
			if err != nil {
				t.Fatal(err)
			}
			defer stderr.Close()

			closeFn, err := setup(dir, Options{}, stderr)
			if err != nil {
				t.Fatal(err)
			}
			defer closeFn()

			info, err := os.Stat(dir)
			if err != nil {
				t.Fatal(err)
			}

			if got := info.Mode().Perm(); got != 0o700 {
				t.Errorf("log folder mode %#o, want 0700", got)
			}
		})
	}
}

// TestHandlerLogsATypedNilError: an attribute holding a typed nil error
// pointer is written like any other record, without a panic.
func TestHandlerLogsATypedNilError(t *testing.T) {
	var buf bytes.Buffer
	h := newHandler(sink{out: &buf, level: slog.LevelDebug, blocks: true})
	logger := slog.New(h)

	var pathErr *os.PathError // typed-nil error pointer
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("logger panicked on typed-nil error attr: %v", r)
		}
	}()

	logger.Info("operation finished", "err", pathErr)

	if !strings.Contains(buf.String(), "operation finished") {
		t.Errorf("record missing: %q", buf.String())
	}
}
