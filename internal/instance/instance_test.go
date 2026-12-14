//go:build unix

package instance

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcquireAndForward(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	primary, forwarded, err := Acquire(Options{Dir: dir, Key: "default"})
	if err != nil {
		t.Fatalf("primary Acquire: %v", err)
	}

	if forwarded || primary == nil {
		t.Fatalf("primary Acquire = (%v, %v), want non-nil, false", primary, forwarded)
	}
	defer func() { _ = primary.Close() }()

	var received atomic.Int32
	primary.Serve(func(cmd string) error {
		if cmd == CommandNewWindow {
			received.Add(1)
		}

		return nil
	})

	second, forwarded, err := Acquire(Options{Dir: dir, Key: "default"})
	if err != nil {
		t.Fatalf("secondary Acquire: %v", err)
	}

	if !forwarded || second != nil {
		t.Fatalf("secondary Acquire = (%v, %v), want nil, true", second, forwarded)
	}

	if got := received.Load(); got != 1 {
		t.Fatalf("received %d commands, want 1", got)
	}

	// Closing releases the lock and removes the socket so a new primary can claim.
	if err = primary.Close(); err != nil {
		t.Fatalf("primary Close: %v", err)
	}

	next, forwarded, err := Acquire(Options{Dir: dir, Key: "default"})
	if err != nil {
		t.Fatalf("next Acquire: %v", err)
	}

	if forwarded || next == nil {
		t.Fatalf("next Acquire = (%v, %v), want non-nil, false", next, forwarded)
	}
	defer func() { _ = next.Close() }()
}

func TestForwardBeforeServeStarts(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	primary, forwarded, err := Acquire(Options{Dir: dir, Key: "default"})
	if err != nil || forwarded {
		t.Fatalf("primary Acquire: forwarded=%v err=%v", forwarded, err)
	}
	defer func() { _ = primary.Close() }()

	done := make(chan error, 1)
	go func() {
		_, fwd, aerr := Acquire(Options{Dir: dir, Key: "default", DialTimeout: 2 * time.Second, IOTimeout: 2 * time.Second})
		if aerr != nil {
			done <- aerr

			return
		}

		if !fwd {
			done <- io.ErrUnexpectedEOF

			return
		}

		done <- nil
	}()

	time.Sleep(50 * time.Millisecond)

	var got atomic.Int32
	primary.Serve(func(cmd string) error {
		if cmd == CommandNewWindow {
			got.Add(1)
		}

		return nil
	})

	if err := <-done; err != nil {
		t.Fatalf("secondary Acquire before Serve failed: %v", err)
	}

	if got.Load() != 1 {
		t.Fatalf("received %d commands, want 1", got.Load())
	}
}

func TestSeparateKeysDoNotCollide(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	a, fwdA, err := Acquire(Options{Dir: dir, Key: "default"})
	if err != nil || fwdA {
		t.Fatalf("Acquire default: fwd=%v err=%v", fwdA, err)
	}
	defer func() { _ = a.Close() }()

	b, fwdB, err := Acquire(Options{Dir: dir, Key: "analytics"})
	if err != nil || fwdB {
		t.Fatalf("Acquire analytics: fwd=%v err=%v", fwdB, err)
	}
	defer func() { _ = b.Close() }()
}

func TestStaleSocketCleanedOnClaim(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	_, sockPath, err := resolvePaths(dir, "default")
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a leftover socket file from a SIGKILLed process.
	if err = os.WriteFile(sockPath, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	inst, forwarded, err := Acquire(Options{Dir: dir, Key: "default"})
	if err != nil || forwarded || inst == nil {
		t.Fatalf("Acquire over stale socket = (%v, %v, %v)", inst, forwarded, err)
	}
	defer func() { _ = inst.Close() }()
}

func TestLongDirUsesShortSocketFallback(t *testing.T) {
	t.Parallel()

	longDir := filepath.Join(t.TempDir(), strings.Repeat("a", 50), strings.Repeat("b", 50))

	inst, forwarded, err := Acquire(Options{Dir: longDir, Key: "default"})
	if err != nil || forwarded || inst == nil {
		t.Fatalf("Acquire with long dir = (%v, %v, %v)", inst, forwarded, err)
	}
	defer func() { _ = inst.Close() }()

	if n := len(inst.SocketPath()); n > maxSunPathBytes {
		t.Fatalf("socket path too long: %d bytes (%q)", n, inst.SocketPath())
	}

	var got atomic.Int32
	inst.Serve(func(string) error {
		got.Add(1)

		return nil
	})

	_, fwd, err := Acquire(Options{Dir: longDir, Key: "default"})
	if err != nil || !fwd {
		t.Fatalf("secondary with long dir: fwd=%v err=%v", fwd, err)
	}

	if got.Load() != 1 {
		t.Fatalf("received %d commands, want 1", got.Load())
	}
}

func TestBoundedCommandHandling(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	inst, forwarded, err := Acquire(Options{Dir: dir, Key: "default", IOTimeout: time.Second})
	if err != nil || forwarded {
		t.Fatalf("Acquire: fwd=%v err=%v", forwarded, err)
	}
	defer func() { _ = inst.Close() }()

	var accepted atomic.Int32
	inst.Serve(func(string) error {
		accepted.Add(1)

		return nil
	})

	sendRaw := func(payload string) string {
		var d net.Dialer
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		c, derr := d.DialContext(ctx, "unix", inst.SocketPath())
		if derr != nil {
			t.Fatalf("dial: %v", derr)
		}
		defer func() { _ = c.Close() }()

		_ = c.SetDeadline(time.Now().Add(time.Second))
		_, _ = io.WriteString(c, payload)

		reply, _ := readBoundedLine(c, MaxCommandBytes)

		return reply
	}

	// Oversized payload is rejected cleanly.
	if got := sendRaw(strings.Repeat("x", MaxCommandBytes+64) + "\n"); got != replyErr {
		t.Fatalf("oversized reply = %q, want %q", got, replyErr)
	}

	// Unknown command is rejected cleanly.
	if got := sendRaw("bogus\n"); got != replyErr {
		t.Fatalf("unknown command reply = %q, want %q", got, replyErr)
	}

	// Valid command right after still succeeds.
	if got := sendRaw(CommandNewWindow + "\n"); got != replyOK {
		t.Fatalf("valid command reply = %q, want %q", got, replyOK)
	}

	if accepted.Load() != 1 {
		t.Fatalf("accepted = %d, want 1", accepted.Load())
	}

	// OpenCommand boundary: exact MaxCommandBytes-1 (plus '\n' == MaxCommandBytes)
	// succeeds; +1 byte fails cleanly.
	maxPathLen := MaxCommandBytes - len(CommandOpenPrefix) - 1
	exactPath := "/" + strings.Repeat("p", maxPathLen-1)
	openCmd, err := OpenCommand(exactPath)
	if err != nil {
		t.Fatalf("OpenCommand at exact cap: %v", err)
	}

	if _, err := OpenCommand(exactPath + "x"); err == nil {
		t.Fatal("OpenCommand over cap succeeded")
	}

	if _, err := OpenCommand("/bad\npath"); err == nil {
		t.Fatal("OpenCommand with newline succeeded")
	}

	if _, fwd, err := Acquire(Options{Dir: dir, Key: "default", Command: openCmd}); err != nil || !fwd {
		t.Fatalf("Acquire forwarding open command at cap: fwd=%v err=%v", fwd, err)
	}

	if accepted.Load() != 2 {
		t.Fatalf("accepted after open command = %d, want 2", accepted.Load())
	}
}

// acquireOnce claims the primary in dir and closes it at the end of the test.
func acquireOnce(t *testing.T, dir string) error {
	t.Helper()

	inst, _, err := Acquire(Options{Dir: dir, Key: "default"})
	if err == nil && inst != nil {
		t.Cleanup(func() { _ = inst.Close() })
	}

	return err
}

func assertDirMode(t *testing.T, dir string, want os.FileMode) {
	t.Helper()

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}

	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s: mode %#o, want %#o", dir, got, want)
	}
}

// TestAcquireMakesTheInstanceFolderPrivate: the folder that holds the lock
// and the socket ends 0700, even when it existed with wider access.
func TestAcquireMakesTheInstanceFolderPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bqui")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := acquireOnce(t, dir); err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	assertDirMode(t, dir, 0o700)
}

// TestAcquireRefusesAFileAsTheInstanceFolder: a regular file where the folder
// should be is an error that names the path.
func TestAcquireRefusesAFileAsTheInstanceFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bqui")
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	err := acquireOnce(t, dir)
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("Acquire = %v, want an error naming %s", err, dir)
	}
}

// TestAcquireFollowsALinkToAPrivateFolder: a user may link the cache folder
// elsewhere; a link to a folder of theirs works and stays a link.
func TestAcquireFollowsALinkToAPrivateFolder(t *testing.T) {
	target := filepath.Join(t.TempDir(), "real")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(t.TempDir(), "bqui")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if err := acquireOnce(t, link); err != nil {
		t.Fatalf("Acquire through a link: %v", err)
	}

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}

	if info.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}

	assertDirMode(t, target, 0o700)
}
