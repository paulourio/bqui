package logs

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/fsbound"
)

const (
	crashName   = "crash.log"
	crashPrefix = "crash-"
	crashSuffix = ".log"
	// crashStamp formats the second an archived report is named after.
	crashStamp  = "20060102-150405"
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

	stamp := info.ModTime().Format(crashStamp)

	// The next number after the newest report of this second, so the
	// new report sorts last and pruning never removes it first.
	seq := nextCrashSeq(dir, stamp)
	for exists(filepath.Join(dir, archiveName(stamp, seq))) {
		seq++
	}

	archived := filepath.Join(dir, archiveName(stamp, seq))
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

// crashFile is one archived crash report's name, parsed.
type crashFile struct {
	name  string
	stamp string // its second, as crashStamp formats it
	seq   int    // 1 for crash-<stamp>.log, N for crash-<stamp>-N.log
}

// crashSeq parses an archived report's name: crash-<stamp>.log is
// number 1 of that second, crash-<stamp>-N.log (N ≥ 2) number N. Other
// names are not ok.
func crashSeq(name string) (stamp string, seq int, ok bool) {
	rest, ok := strings.CutPrefix(name, crashPrefix)
	if !ok {
		return "", 0, false
	}

	rest, ok = strings.CutSuffix(rest, crashSuffix)
	if !ok || len(rest) < len(crashStamp) {
		return "", 0, false
	}

	stamp, tail := rest[:len(crashStamp)], rest[len(crashStamp):]
	if tail == "" {
		return stamp, 1, true
	}

	digits, ok := strings.CutPrefix(tail, "-")
	if !ok || digits == "" || strings.Trim(digits, "0123456789") != "" {
		return "", 0, false
	}

	n, err := strconv.Atoi(digits)
	if err != nil || n < 2 {
		return "", 0, false
	}

	return stamp, n, true
}

// archiveName is the file name of report seq of the second stamp.
func archiveName(stamp string, seq int) string {
	if seq <= 1 {
		return crashPrefix + stamp + crashSuffix
	}

	return fmt.Sprintf("%s%s-%d%s", crashPrefix, stamp, seq, crashSuffix)
}

// archivedCrashes lists the archived reports in dir, oldest first:
// by second, then by number within the second.
func archivedCrashes(dir string) []crashFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var list []crashFile

	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}

		if stamp, seq, ok := crashSeq(e.Name()); ok {
			list = append(list, crashFile{name: e.Name(), stamp: stamp, seq: seq})
		}
	}

	slices.SortFunc(list, func(a, b crashFile) int {
		if c := strings.Compare(a.stamp, b.stamp); c != 0 {
			return c
		}

		return a.seq - b.seq
	})

	return list
}

// nextCrashSeq is one past the highest number archived for stamp (1
// when there is none).
func nextCrashSeq(dir, stamp string) int {
	seq := 1

	for _, a := range archivedCrashes(dir) {
		if a.stamp == stamp {
			seq = max(seq, a.seq+1)
		}
	}

	return seq
}

// pruneCrashes removes the oldest archived reports beyond keep. Names
// bqui did not write are left alone.
func pruneCrashes(dir string, keep int) {
	list := archivedCrashes(dir)

	for len(list) > keep {
		_ = os.Remove(filepath.Join(dir, list[0].name))
		list = list[1:]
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
