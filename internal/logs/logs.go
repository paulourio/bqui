// Package logs sets up bqui's log under ~/Library/Logs/bqui: a detailed
// file with size-based rotation, a quiet terminal, and crash reports.
package logs

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"
)

const (
	logName   = "bqui.log"
	crashName = "crash.log"
	maxSize   = 5 << 20 // rotate bqui.log beyond this
	keep      = 3       // bqui.log.1 .. bqui.log.3
	dirPerm   = 0o750
	filePerm  = 0o600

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
//   - The file takes every record from Debug up, with its source line.
//     Multi-line values, such as stacks, follow their line as an
//     indented block. It rotates at 5 MiB, during the run too, and
//     keeps 3 older files.
//   - The terminal, when stderr goes somewhere, shows warnings and
//     errors only (everything in verbose mode), with a short time
//     stamp and a line count in place of multi-line values. It never
//     blocks the caller: a terminal that stops reading loses records,
//     not time.
//   - When stderr goes nowhere (/dev/null: launched from Finder), fd 2
//     is pointed at the log, so what native code and the Go runtime
//     write there is kept.
//   - Go crash output goes to dir/crash.log.
func Setup(dir string, verbose bool) (closeFn func(), err error) {
	return setup(dir, verbose, os.Stderr)
}

func setup(dir string, verbose bool, stderr *os.File) (func(), error) {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return func() {}, fmt.Errorf("logs: %w", err)
	}

	discarded := stderrDiscarded(stderr)

	var reopened func(*os.File)
	if discarded {
		reopened = sendFd2
	}

	file, err := openRotating(filepath.Join(dir, logName), maxSize, keep, reopened)
	if err != nil {
		return func() {}, err
	}

	sinks := []sink{{out: file, level: slog.LevelDebug, blocks: true}}

	var term *queuedWriter

	if !discarded {
		term = newQueuedWriter(stderr, queueLines)
		sinks = append(sinks, sink{out: term, level: termLevel(verbose), terse: true, elsewhere: " in " + logName})
	}

	h := newHandler(sinks...)
	logger := slog.New(h)
	slog.SetDefault(logger)

	logger.Info("bqui started", "pid", os.Getpid(), "verbose", verbose)

	crash, err := os.OpenFile(filepath.Join(dir, crashName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePerm)
	if err == nil {
		_ = debug.SetCrashOutput(crash, debug.CrashOptions{})
		_ = crash.Close() // SetCrashOutput keeps its own copy.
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

func termLevel(verbose bool) slog.Level {
	if verbose {
		return slog.LevelDebug
	}

	return slog.LevelWarn
}
