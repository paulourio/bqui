package logs

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeSample writes a stand-in for macOS's sample tool: it records its
// arguments in the -file target ($5).
func fakeSample(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho \"$@\" > \"$5\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	return path
}

func stallFiles(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	var names []string

	for _, e := range entries {
		if strings.HasPrefix(e.Name(), samplePrefix) {
			names = append(names, e.Name())
		}
	}

	slices.Sort(names)

	return names
}

// TestSamplerLimits crosses the bounds: one run at a time, runs per
// launch (the fourth does nothing) and files kept (older stall files
// are removed, an unrelated file is not).
func TestSamplerLimits(t *testing.T) {
	dir := t.TempDir()

	for _, n := range []string{"stall-20260101-000000.000.txt", "stall-20260102-000000.000.txt", "bqui.log"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	stamp := 0
	s := NewSampler(dir, slog.New(slog.DiscardHandler))
	s.Command, s.Keep, s.pid = fakeSample(t), 3, 4242
	s.now = func() string { stamp++; return fmt.Sprintf("20261130-00000%d.000", stamp) }

	var paths []string

	for range 4 {
		p := s.Sample()
		if p != "" && s.Sample() != "" {
			t.Error("a second run started while one was in progress")
		}

		s.wg.Wait()

		paths = append(paths, p)
	}

	if paths[3] != "" {
		t.Errorf("fourth run started: %q", paths[3])
	}

	want := []string{"stall-20261130-000001.000.txt", "stall-20261130-000002.000.txt", "stall-20261130-000003.000.txt"}
	if got := stallFiles(t, dir); !slices.Equal(got, want) {
		t.Errorf("stall files = %v, want %v", got, want)
	}

	if _, err := os.Stat(filepath.Join(dir, "bqui.log")); err != nil {
		t.Errorf("pruning touched another file: %v", err)
	}

	b, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}

	if got, want := strings.TrimSpace(string(b)), "4242 3 -mayDie -file "+paths[0]; got != want {
		t.Errorf("sample args = %q, want %q", got, want)
	}
}

// TestSamplerUnderLimit is the control: with room left, nothing is
// removed.
func TestSamplerUnderLimit(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "stall-20260101-000000.000.txt")

	if err := os.WriteFile(old, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := NewSampler(dir, slog.New(slog.DiscardHandler))
	s.Command = fakeSample(t)

	if s.Sample() == "" {
		t.Fatal("first run did not start")
	}

	s.wg.Wait()

	if got := stallFiles(t, dir); len(got) != 2 {
		t.Errorf("stall files = %v, want the old one and the new one", got)
	}
}

func TestSamplerMissingTool(t *testing.T) {
	var buf strings.Builder

	s := NewSampler(t.TempDir(), slog.New(slog.NewTextHandler(&buf, nil)))
	s.Command = filepath.Join(t.TempDir(), "no-such-sample")

	s.Sample()
	s.wg.Wait()

	if !strings.Contains(buf.String(), "stall sample failed") {
		t.Errorf("no warning for a missing tool: %q", buf.String())
	}
}

// TestSamplerKeepsSamplesPrivate: the tool writes the file under its own
// umask (0644 here); the sampler leaves it 0600.
func TestSamplerKeepsSamplesPrivate(t *testing.T) {
	tool := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\numask 022\necho \"$@\" > \"$5\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	s := NewSampler(t.TempDir(), slog.New(slog.DiscardHandler))
	s.Command = tool

	path := s.Sample()
	if path == "" {
		t.Fatal("first run did not start")
	}

	s.wg.Wait()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("sample file mode %#o, want 0600", got)
	}
}
