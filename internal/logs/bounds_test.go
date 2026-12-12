package logs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRotationDuringRun crosses the size bound twice past keep: each
// rotation shifts the files, the oldest drops off, and no file but the
// one being written exceeds max.
func TestRotationDuringRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logName)

	var reopens int

	r, err := openRotating(path, 100, 2, func(*os.File) { reopens++ })
	if err != nil {
		t.Fatal(err)
	}

	line := []byte(strings.Repeat("x", 39) + "\n") // 40 bytes: two fit, the third rotates

	for i := range 10 {
		if _, err := fmt.Fprintf(r, "%d%s", i, line[1:]); err != nil {
			t.Fatal(err)
		}
	}

	_ = r.Close()

	if reopens != 5 { // the first open and 4 rotations
		t.Errorf("reopened %d times", reopens)
	}

	for name, first := range map[string]byte{logName: '8', logName + ".1": '6', logName + ".2": '4'} {
		b := read(t, filepath.Join(dir, name))
		if len(b) != 80 || b[0] != first {
			t.Errorf("%s = %d bytes starting %q, want 80 starting %q", name, len(b), b[0], first)
		}
	}

	if _, err := os.Stat(path + ".3"); err == nil {
		t.Error("kept more than 2 old files")
	}
}

// TestRotationUnderBound is the control: writes that end exactly at max
// do not rotate, and an existing file's size counts.
func TestRotationUnderBound(t *testing.T) {
	path := filepath.Join(t.TempDir(), logName)
	if err := os.WriteFile(path, make([]byte, 60), 0o600); err != nil {
		t.Fatal(err)
	}

	r, err := openRotating(path, 100, 2, nil)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = r.Write(make([]byte, 40))
	_ = r.Close()

	if _, err := os.Stat(path + ".1"); err == nil {
		t.Error("rotated at exactly max")
	}

	r, _ = openRotating(path, 100, 2, nil)
	_, _ = r.Write([]byte{1})
	_ = r.Close()

	if _, err := os.Stat(path + ".1"); err != nil {
		t.Error("did not rotate one byte past max")
	}
}

// blockedWriter blocks every Write until released.
type blockedWriter struct {
	release chan struct{}
	mu      sync.Mutex
	buf     bytes.Buffer
}

func (w *blockedWriter) Write(p []byte) (int, error) {
	<-w.release

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.buf.Write(p)
}

// waitTaken waits until the run loop has taken every queued write (and
// is blocked writing the last one).
func waitTaken(t *testing.T, w *queuedWriter) {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); len(w.queue) > 0; {
		if time.Now().After(deadline) {
			t.Fatal("the run loop never took the write")
		}

		time.Sleep(time.Millisecond)
	}
}

// TestTerminalNeverBlocks: with the terminal not reading, writes return
// at once; past the queue they are dropped and counted, and the count
// is written once the terminal reads again.
func TestTerminalNeverBlocks(t *testing.T) {
	out := &blockedWriter{release: make(chan struct{})}
	w := newQueuedWriter(out, 4)

	start := time.Now()

	_, _ = fmt.Fprintf(w, "line 0\n")
	waitTaken(t, w)

	for i := 1; i < 20; i++ {
		_, _ = fmt.Fprintf(w, "line %d\n", i)
	}

	if took := time.Since(start); took > time.Second {
		t.Fatalf("writes blocked for %v", took)
	}

	close(out.release)
	w.Close(5 * time.Second)

	got := out.buf.String()

	// One write is in the run loop's hands, 4 wait in the queue, the
	// remaining 15 are dropped; the drop note comes before the next
	// line written.
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 6 || !slices.Contains(lines, "bqui: 15 log records not shown here: the terminal was not reading (see bqui.log)") {
		t.Errorf("terminal got:\n%s", got)
	}

	if _, err := w.Write([]byte("after close\n")); err != nil || strings.Contains(out.buf.String(), "after close") {
		t.Error("a write after close reached the terminal")
	}
}

// TestTerminalUnderQueue is the control: within the queue nothing is
// dropped.
func TestTerminalUnderQueue(t *testing.T) {
	out := &blockedWriter{release: make(chan struct{})}
	w := newQueuedWriter(out, 4)

	_, _ = fmt.Fprintf(w, "line 0\n")
	waitTaken(t, w)

	for i := 1; i < 5; i++ { // 4 queued behind the one being written
		_, _ = fmt.Fprintf(w, "line %d\n", i)
	}

	close(out.release)
	w.Close(5 * time.Second)

	if got := out.buf.String(); strings.Contains(got, "not shown") || strings.Count(got, "line ") != 5 {
		t.Errorf("terminal got:\n%s", got)
	}
}

// TestCrashArchiveKeepsNewest crosses the archive bound: with 5 old
// reports, archiving a sixth removes the oldest only.
func TestCrashArchiveKeepsNewest(t *testing.T) {
	dir := t.TempDir()

	old := []string{"crash-20260101-000000.log", "crash-20260102-000000.log", "crash-20260103-000000.log", "crash-20260104-000000.log", "crash-20260105-000000.log"}
	for _, n := range append(old, "bqui.log", "stall-20260101-000000.000.txt") {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	live := filepath.Join(dir, crashName)
	if err := os.WriteFile(live, []byte("\nfatal error: concurrent map writes\n\ngoroutine 7 [running]:\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	when := time.Date(2026, 12, 3, 16, 4, 5, 0, time.Local)
	_ = os.Chtimes(live, when, when)

	c, err := archiveCrash(dir)
	if err != nil || c.File == "" {
		t.Fatalf("archiveCrash = %v, %v", c, err)
	}

	if c.Summary != "fatal error: concurrent map writes" || filepath.Base(c.File) != "crash-20261203-160405.log" {
		t.Errorf("crash = %+v", c)
	}

	entries, _ := os.ReadDir(dir)

	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}

	want := slices.Concat(old[1:], []string{"bqui.log", "crash-20261203-160405.log", "stall-20260101-000000.000.txt"})
	slices.Sort(want)

	if !slices.Equal(names, want) {
		t.Errorf("files = %v\nwant    %v", names, want)
	}
}

// TestCrashArchiveNothingToDo is the control: an empty or missing
// crash.log is no crash, and a second report from the same second gets
// its own name.
func TestCrashArchiveNothingToDo(t *testing.T) {
	dir := t.TempDir()

	if c, err := archiveCrash(dir); c.File != "" || err != nil {
		t.Errorf("missing crash.log: %v, %v", c, err)
	}

	live := filepath.Join(dir, crashName)
	_ = os.WriteFile(live, nil, 0o600)

	if c, err := archiveCrash(dir); c.File != "" || err != nil {
		t.Errorf("empty crash.log: %v, %v", c, err)
	}

	when := time.Date(2026, 12, 3, 16, 4, 5, 0, time.Local)

	for _, want := range []string{"crash-20261203-160405.log", "crash-20261203-160405-2.log"} {
		_ = os.WriteFile(live, []byte("panic: x\n"), 0o600)
		_ = os.Chtimes(live, when, when)

		if c, err := archiveCrash(dir); err != nil || c.File == "" || filepath.Base(c.File) != want {
			t.Errorf("archiveCrash = %+v, %v, want %s", c, err, want)
		}
	}
}

// TestCrashArchiveSameSecondKeepsNewest archives ten reports from one
// second: each new one survives its own pruning, and the five newest
// stay. A report of a later second outlives every report of an earlier
// one, whatever their numbers. TestCrashArchiveKeepsNewest and
// TestCrashArchiveNothingToDo are the controls.
func TestCrashArchiveSameSecondKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, crashName)

	crash := func(when time.Time) Crash {
		t.Helper()

		_ = os.WriteFile(live, []byte("panic: x\n"), 0o600)
		_ = os.Chtimes(live, when, when)

		c, err := archiveCrash(dir)
		if err != nil || c.File == "" {
			t.Fatalf("archiveCrash = %+v, %v", c, err)
		}

		if !exists(c.File) {
			t.Fatalf("%s was pruned as soon as it was archived", filepath.Base(c.File))
		}

		return c
	}

	names := func() []string {
		entries, _ := os.ReadDir(dir)

		var out []string
		for _, e := range entries {
			out = append(out, e.Name())
		}

		return out
	}

	a := time.Date(2026, 12, 3, 16, 4, 5, 0, time.Local)
	for range 10 {
		crash(a)
	}

	var want []string
	for i := 6; i <= 10; i++ {
		want = append(want, fmt.Sprintf("crash-20261203-160405-%d.log", i))
	}

	slices.Sort(want)

	if got := names(); !slices.Equal(got, want) {
		t.Errorf("same second: files = %v\nwant %v", got, want)
	}

	b := a.Add(time.Second)
	crash(b)

	got := names()
	if !slices.Contains(got, "crash-20261203-160406.log") || slices.Contains(got, "crash-20261203-160405-6.log") || len(got) != 5 {
		t.Errorf("later second: files = %v, want crash-20261203-160406.log kept over -6 of the earlier second", got)
	}
}

// TestRecordsStayWhole logs from many goroutines into one sink: every
// line is a complete record and every block follows its own line.
func TestRecordsStayWhole(t *testing.T) {
	var buf bytes.Buffer

	h := newHandler(sink{out: &buf, level: slog.LevelDebug, blocks: true})
	log := slog.New(h)

	var wg sync.WaitGroup

	for g := range 8 {
		wg.Go(func() {
			for i := range 200 {
				log.Info("record", "g", g, "i", i, "stack", fmt.Sprintf("g%d-i%d line 1\ng%d-i%d line 2", g, i, g, i))
			}
		})
	}

	wg.Wait()

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 8*200*4 {
		t.Fatalf("%d lines", len(lines))
	}

	for i := 0; i < len(lines); i += 4 {
		var g, n int
		_, attrs, _ := strings.Cut(lines[i], " g=")
		if _, err := fmt.Sscanf(attrs, "%d i=%d", &g, &n); err != nil {
			t.Fatalf("line %d = %q: %v", i, lines[i], err)
		}

		tag := fmt.Sprintf("g%d-i%d", g, n)
		if lines[i+1] != "\t[stack]" || lines[i+2] != "\t"+tag+" line 1" || lines[i+3] != "\t"+tag+" line 2" {
			t.Fatalf("record %s split: %q", tag, lines[i:i+4])
		}
	}
}

// TestErrorValuesSpanningLines: an error whose text spans lines becomes
// a block too; a one-line error stays on the line.
func TestErrorValuesSpanningLines(t *testing.T) {
	var buf bytes.Buffer

	log := slog.New(newHandler(sink{out: &buf, level: slog.LevelInfo, blocks: true}))
	log.Error("failed", "err", errors.New("first\nsecond"), "short", io.EOF)

	want := "err=\"(2 lines below)\" short=EOF\n\t[err]\n\tfirst\n\tsecond\n"
	if got := buf.String(); !strings.HasSuffix(got, want) {
		t.Errorf("got %q, want suffix %q", got, want)
	}
}
