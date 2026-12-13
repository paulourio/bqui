package logs

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTool(t *testing.T, script string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestSamplerNilLogger(t *testing.T) {
	s := NewSampler(t.TempDir(), nil)
	s.Command = filepath.Join(t.TempDir(), "no-such-sample")

	if s.Sample() == "" {
		t.Fatal("run did not start")
	}

	s.wg.Wait() // a nil Log used to panic in the background goroutine
}

func TestSamplerBoundsToolOutput(t *testing.T) {
	var buf strings.Builder

	s := NewSampler(t.TempDir(), slog.New(slog.NewTextHandler(&buf, nil)))
	// 1 MiB of output on stderr, then a failure.
	s.Command = writeTool(t, "head -c 1048576 /dev/zero | tr '\\0' x >&2\nexit 3\n")

	s.Sample()
	s.wg.Wait()

	log := buf.String()
	if !strings.Contains(log, "stall sample failed") || !strings.Contains(log, "cut at 65536 bytes") {
		t.Errorf("no bounded failure warning: %.200q", log)
	}

	if !strings.Contains(log, strings.Repeat("x", sampleOutputBytes)) || strings.Contains(log, strings.Repeat("x", sampleOutputBytes+1)) {
		t.Errorf("warning does not hold exactly the first %d bytes of output", sampleOutputBytes)
	}

	// Control: output under the bound is kept whole, without the note.
	buf.Reset()

	s2 := NewSampler(t.TempDir(), slog.New(slog.NewTextHandler(&buf, nil)))
	s2.Command = writeTool(t, "echo short failure >&2\nexit 3\n")
	s2.Sample()
	s2.wg.Wait()

	if log := buf.String(); !strings.Contains(log, "short failure") || strings.Contains(log, "cut at") {
		t.Errorf("short output = %q", log)
	}
}

func TestSamplerDoesNotWaitForOutputHolders(t *testing.T) {
	s := NewSampler(t.TempDir(), slog.New(slog.DiscardHandler))
	// The tool exits at once but leaves a child holding its output.
	s.Command = writeTool(t, "sleep 8 &\nexit 0\n")

	start := time.Now()

	s.Sample()
	s.wg.Wait()

	if d := time.Since(start); d > sampleWaitDelay+3*time.Second {
		t.Errorf("run took %v; Wait should give up %v after the tool exits", d, sampleWaitDelay)
	}
}
