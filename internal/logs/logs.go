// Package logs sets up bqui's log under ~/Library/Logs/bqui: a detailed
// file with size-based rotation, a quiet terminal, and crash reports.
package logs

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

const (
	logName  = "bqui.log"
	maxSize  = 5 << 20 // rotate bqui.log beyond this
	keep     = 3       // bqui.log.1 .. bqui.log.3
	dirPerm  = 0o700
	filePerm = 0o600

	// termDrain bounds how long closing waits for the terminal.
	termDrain = 200 * time.Millisecond
)

// DefaultDir is ~/Library/Logs/bqui.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("logs: %w", err)
	}

	return filepath.Join(home, "Library", "Logs", "bqui"), nil
}

// Setup makes dir/bqui.log the default slog destination and returns the
// func that closes it (call it on exit).
//
//   - The file takes every record from Info up (from Debug in verbose
//     mode), with its source line: debug records carry SQL, Compose
//     prompts and replies, schemas and agent stderr, kept only on a run
//     with --verbose. Multi-line values, such as stacks, follow their
//     line as an indented block. It rotates at 5 MiB, during the run too, and
//     keeps 3 older files.
//   - The terminal, when stderr goes somewhere, shows warnings and
//     errors only (everything in verbose mode), with a short time
//     stamp and a line count in place of multi-line values. It never
//     blocks the caller: a terminal that stops reading loses records,
//     not time.
//   - When stderr goes nowhere (/dev/null: launched from Finder), fd 2
//     is pointed at the log, so what native code and the Go runtime
//     write there is kept.
//   - Go crash output goes to dir/crash.log, after a first line that
//     names the build. A report the previous run left there moves to
//     crash-<time>.log (the newest 5 are kept) and is announced in the
//     log with the build that crashed.
func Setup(dir string, opts Options) (closeFn func(), err error) {
	return setup(dir, opts, os.Stderr)
}

// Options are what the log records about this run.
type Options struct {
	// Verbose keeps debug records in the file and shows every level on
	// the terminal too.
	Verbose bool
	// Build describes the binary (see Build); it goes on the first
	// record and at the top of crash.log.
	Build []slog.Attr
}

func setup(dir string, opts Options, stderr *os.File) (func(), error) {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return func() {}, fmt.Errorf("logs: %w", err)
	}

	tightenErr := tightenDir(dir)

	discarded := stderrDiscarded(stderr)

	var reopened func(*os.File)
	if discarded {
		reopened = sendFd2
	}

	file, err := openRotating(filepath.Join(dir, logName), maxSize, keep, reopened)
	if err != nil {
		return func() {}, err
	}

	sinks := []sink{{out: file, level: fileLevel(opts.Verbose), blocks: true}}

	var term *queuedWriter

	if !discarded {
		term = newQueuedWriter(stderr, queueLines)
		sinks = append(sinks, sink{out: term, level: termLevel(opts.Verbose), terse: true, elsewhere: " in " + logName})
	}

	h := newHandler(sinks...)
	logger := slog.New(h)
	slog.SetDefault(logger)

	started := append([]slog.Attr{slog.Int("pid", os.Getpid()), slog.Bool("verbose", opts.Verbose)}, opts.Build...)
	logger.LogAttrs(context.Background(), slog.LevelInfo, "bqui started", started...)

	if tightenErr != nil {
		logger.Warn("the log folder stays readable by others", "err", tightenErr)
	}

	if c, err := archiveCrash(dir); err != nil {
		logger.Warn("reading the last crash report", "err", err)
	} else if c.File != "" {
		logger.Error("the previous run crashed", "report", c.File, "first_line", c.Summary, "build", c.Build)
	}

	if err := catchCrashes(dir, crashHeader(opts.Build, os.Getpid(), time.Now())); err != nil {
		logger.Warn("crash reports will not be kept", "err", err)
	}

	return func() {
		logger.Info("bqui exiting")

		fileState := h.sinks[0].state
		fileState.mu.Lock()
		_ = file.Close()
		fileState.mu.Unlock()

		if term != nil {
			term.Close(termDrain)
		}
	}, nil
}

// tightenDir makes dir private to the owner when it grants group or other
// access, as a folder from an older bqui (0750) does. MkdirAll leaves an
// existing folder's mode alone.
func tightenDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("logs: %w", err)
	}

	if info.Mode().Perm()&0o077 == 0 {
		return nil
	}

	//nolint:gosec // G302: a folder needs the owner's execute bit (0700).
	if err := os.Chmod(dir, dirPerm); err != nil {
		return fmt.Errorf("logs: %w", err)
	}

	return nil
}

func fileLevel(verbose bool) slog.Level {
	if verbose {
		return slog.LevelDebug
	}

	return slog.LevelInfo
}

func termLevel(verbose bool) slog.Level {
	if verbose {
		return slog.LevelDebug
	}

	return slog.LevelWarn
}
