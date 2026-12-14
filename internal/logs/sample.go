package logs

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	samplePrefix = "stall-"
	sampleSuffix = ".txt"
	// sampleSlack bounds a sample run beyond its sampling time.
	sampleSlack = 20 * time.Second
	// sampleOutputBytes is how much of the tool's own output (not the
	// sample file) a failure log keeps.
	sampleOutputBytes = 64 << 10
	// sampleWaitDelay bounds the wait for the tool's output once it has
	// exited or been killed.
	sampleWaitDelay = 2 * time.Second
)

// Sampler records native stacks of this process with macOS's sample
// tool when the main thread stalls (verbose mode). Go stacks stop at the
// call into AppKit; a native sample shows where AppKit, WebKit or a
// system framework waits.
//
// Each launch samples at most MaxRuns times, one run at a time (a stall
// while a run is in progress is already being sampled), and the folder
// keeps the newest Keep files, removing older ones after each run.
type Sampler struct {
	Dir     string        // where stall-<time>.txt files go
	Command string        // the sample tool
	Seconds int           // sampling time per run
	MaxRuns int32         // runs per launch
	Keep    int           // files kept in Dir
	Log     *slog.Logger  // run failures
	pid     int           // process to sample (0: this one)
	now     func() string // file time stamp (tests)

	runs atomic.Int32
	busy atomic.Bool
	wg   sync.WaitGroup
}

// NewSampler returns a Sampler with bqui's limits: three 3-second
// samples per launch, ten files kept.
func NewSampler(dir string, log *slog.Logger) *Sampler {
	return &Sampler{Dir: dir, Command: "/usr/bin/sample", Seconds: 3, MaxRuns: 3, Keep: 10, Log: log}
}

// Sample starts one sample in the background and returns the file it
// writes, or "" while a run is in progress or once this launch has used
// its runs. It never blocks.
func (s *Sampler) Sample() string {
	if !s.busy.CompareAndSwap(false, true) {
		return ""
	}

	if s.runs.Add(1) > s.MaxRuns {
		s.busy.Store(false)

		return ""
	}

	stamp := time.Now().Format("20060102-150405.000")
	if s.now != nil {
		stamp = s.now()
	}

	path := filepath.Join(s.Dir, samplePrefix+stamp+sampleSuffix)

	pid := s.pid
	if pid == 0 {
		pid = os.Getpid()
	}

	s.wg.Go(func() {
		defer s.busy.Store(false)
		defer s.prune()

		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(s.Seconds)*time.Second+sampleSlack)
		defer cancel()

		//nolint:gosec // G204: a fixed system tool with this process's own pid.
		cmd := exec.CommandContext(ctx, s.Command, strconv.Itoa(pid), strconv.Itoa(s.Seconds), "-mayDie", "-file", path)

		out := &headWriter{max: sampleOutputBytes}
		cmd.Stdout, cmd.Stderr = out, out
		// A child that keeps the output pipe open must not hold Wait.
		cmd.WaitDelay = sampleWaitDelay

		if err := cmd.Run(); err != nil {
			s.logger().Warn("stall sample failed", "cmd", s.Command, "err", err, "output", strings.TrimSpace(out.String()))
		}

		// The tool writes the file under its own umask; a sample holds
		// this process's stacks, so only the owner reads it.
		if err := os.Chmod(path, filePerm); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.logger().Warn("stall sample stays readable by others", "file", path, "err", err)
		}
	})

	return path
}

func (s *Sampler) logger() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}

	return s.Log
}

// headWriter keeps the first max bytes written to it and drops the rest,
// so a tool's output never grows without bound, and never fails a write,
// so the tool is never blocked on its output.
type headWriter struct {
	buf   []byte
	max   int
	total int64
}

func (w *headWriter) Write(p []byte) (int, error) {
	if room := w.max - len(w.buf); room > 0 {
		w.buf = append(w.buf, p[:min(room, len(p))]...)
	}

	w.total += int64(len(p))

	return len(p), nil
}

func (w *headWriter) String() string {
	if w.total > int64(len(w.buf)) {
		return string(w.buf) + "… (cut at " + strconv.Itoa(w.max) + " bytes)"
	}

	return string(w.buf)
}

// prune removes the oldest stall files beyond Keep. Names sort by time.
func (s *Sampler) prune() {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}

	var names []string

	for _, e := range entries {
		if n := e.Name(); e.Type().IsRegular() && strings.HasPrefix(n, samplePrefix) && strings.HasSuffix(n, sampleSuffix) {
			names = append(names, n)
		}
	}

	slices.Sort(names)

	for len(names) > max(s.Keep, 0) {
		if err := os.Remove(filepath.Join(s.Dir, names[0])); err != nil {
			s.logger().Warn("removing an old stall sample", "err", err)
		}

		names = names[1:]
	}
}
