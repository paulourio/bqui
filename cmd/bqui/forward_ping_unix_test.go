//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/instance"
	"github.com/paulourio/bqui/internal/store"
)

// TestForwardOfRefusedPathsOpensNothing: when every path is refused (a
// line break, or too long for the protocol), the launch only learns that
// a bqui runs: the running one receives no command, so it opens no empty
// window. Control: a launch with no path still asks for a new window.
func TestForwardOfRefusedPathsOpensNothing(t *testing.T) {
	cwd := store.CanonicalPath(t.TempDir())
	t.Chdir(cwd)

	nlDir := filepath.Join(cwd, "a\nb")
	if err := os.MkdirAll(nlDir, 0o700); err != nil {
		t.Fatal(err)
	}

	long := "/" + strings.Repeat("x", instance.MaxCommandBytes)

	sockDir := t.TempDir()

	primary, fwd, err := instance.Acquire(instance.Options{Dir: sockDir, Key: "app"})
	if err != nil || fwd || primary == nil {
		t.Fatalf("primary Acquire: %v %v %v", primary, fwd, err)
	}
	t.Cleanup(func() { _ = primary.Close() })

	var (
		mu       sync.Mutex
		received []string
	)

	primary.Serve(func(cmd string) error {
		mu.Lock()
		received = append(received, cmd)
		mu.Unlock()

		return nil
	})

	forward := func(targets ...string) (refused []string) {
		t.Helper()

		cmds, refused := forwardCommands("", targets, nil)

		sec, fwd, err := instance.Acquire(instance.Options{
			Dir: sockDir, Key: "app", Commands: cmds, DialTimeout: time.Second, IOTimeout: time.Second,
		})
		if err != nil || !fwd || sec != nil {
			t.Fatalf("forward %q: %v %v %v", cmds, sec, fwd, err)
		}

		return refused
	}

	if refused := forward(nlDir, long); len(refused) != 2 {
		t.Errorf("refused = %q, want both paths", refused)
	}

	mu.Lock()
	got := len(received)
	mu.Unlock()

	if got != 0 {
		t.Errorf("the running bqui received %q for refused paths only", received)
	}

	forward()

	mu.Lock()
	defer mu.Unlock()

	if len(received) != 1 || received[0] != instance.CommandNewWindow {
		t.Errorf("a launch with no path sent %q, want a new window", received)
	}
}
