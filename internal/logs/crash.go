package logs

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/fsbound"
)

const (
	crashName   = "crash.log"
	crashPrefix = "crash-"
	crashSuffix = ".log"
	keepCrashes = 5
	// crashHead is how much of a crash report is read for its summary.
	crashHead = 64 << 10
	// crashTag starts the line each launch writes at the top of
	// crash.log, before any crash output.
	crashTag = "bqui build: "
)

// Crash describes the crash report a previous run left.
type Crash struct {
	File    string // the archived report
	Summary string // its first line, such as "panic: runtime error: …"
	Build   string // the build that crashed, from the header ("" if none)
}

// archiveCrash moves a crash report the previous run left in crash.log
// to crash-<time>.log, keeps the newest keepCrashes of those, and
// returns it (zero when the last run did not crash).
//
// Each launch starts crash.log with only its header line, so anything
// after that line was written by a run since the last launch. A file
// with no header (from an older bqui) is all report.
func archiveCrash(dir string) (Crash, error) {
	live := filepath.Join(dir, crashName)

	info, err := os.Stat(live)
	if err != nil || info.Size() == 0 {
		return Crash{}, nil //nolint:nilerr // no report: nothing to archive.
	}

	head, err := fsbound.ReadHead(live, crashHead)
	if err != nil {
		return Crash{}, fmt.Errorf("logs: %w", err)
	}

	build, report := splitHeader(string(head))
	if strings.TrimSpace(report) == "" {
		return Crash{}, nil // only the header: that run did not crash
	}

	stamp := info.ModTime().Format("20060102-150405")

	name := crashPrefix + stamp + crashSuffix
	for i := 2; exists(filepath.Join(dir, name)); i++ {
		name = fmt.Sprintf("%s%s-%d%s", crashPrefix, stamp, i, crashSuffix)
	}

	archived := filepath.Join(dir, name)
	if err := os.Rename(live, archived); err != nil {
		return Crash{}, fmt.Errorf("logs: %w", err)
	}

	pruneCrashes(dir, keepCrashes)

	return Crash{File: archived, Summary: crashSummary(report), Build: build}, nil
}

// crashHeader is the line a launch writes at the top of crash.log.
func crashHeader(build []slog.Attr, pid int, started time.Time) string {
	var b strings.Builder

	b.WriteString(crashTag)

	for _, a := range build {
		fmt.Fprintf(&b, "%s=%s ", a.Key, a.Value)
	}

	fmt.Fprintf(&b, "pid=%d started=%s\n", pid, started.Format(time.RFC3339))

	return b.String()
}

// splitHeader separates the header's build description from the report.
func splitHeader(content string) (build, report string) {
	rest, ok := strings.CutPrefix(content, crashTag)
	if !ok {
		return "", content
	}

	build, report, _ = strings.Cut(rest, "\n")

	return build, report
}

// crashSummary is the report's first non-empty line: Go starts one with
// "panic: …" or "fatal error: …".
func crashSummary(report string) string {
	for line := range strings.Lines(report) {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}

	return ""
}

// pruneCrashes removes the oldest archived reports beyond keep. Names
// sort by time.
func pruneCrashes(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	var names []string

	for _, e := range entries {
		if n := e.Name(); e.Type().IsRegular() && strings.HasPrefix(n, crashPrefix) && strings.HasSuffix(n, crashSuffix) {
			names = append(names, n)
		}
	}

	slices.Sort(names)

	for len(names) > keep {
		_ = os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}

// catchCrashes starts a fresh crash.log with header and sends this
// run's Go crash output (an unrecovered panic, a fatal runtime error)
// after it.
func catchCrashes(dir, header string) error {
	f, err := os.OpenFile(filepath.Join(dir, crashName), os.O_CREATE|os.O_TRUNC|os.O_WRONLY|os.O_APPEND, filePerm)
	if err != nil {
		return fmt.Errorf("logs: %w", err)
	}

	defer func() { _ = f.Close() }() // SetCrashOutput keeps its own copy.

	if _, err := f.WriteString(header); err != nil {
		return fmt.Errorf("logs: %w", err)
	}

	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		return fmt.Errorf("logs: %w", err)
	}

	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)

	return err == nil
}
