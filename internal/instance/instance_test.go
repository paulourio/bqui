//go:build unix

package instance

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

// TestForwardKeepsTrailingSpaceAndDropsAnUnterminatedCommand: a forwarded
// path keeps its trailing space, and a client that closes before the line
// break runs no command.
func TestForwardKeepsTrailingSpaceAndDropsAnUnterminatedCommand(t *testing.T) {
	dir := t.TempDir()
	inst, forwarded, err := Acquire(Options{Dir: dir, Key: "repro"})
	if err != nil || forwarded {
		t.Fatalf("Acquire primary: forwarded=%v, err=%v", forwarded, err)
	}
	defer func() { _ = inst.Close() }()

	var mu sync.Mutex
	var got []string
	inst.Serve(func(cmd string) error {
		mu.Lock()
		got = append(got, cmd)
		mu.Unlock()
		return nil
	})

	// A path that ends with a space.
	wantPath := "/tmp/Q4 Revenue "
	cmd, err := OpenCommand(wantPath)
	if err != nil {
		t.Fatalf("OpenCommand(%q): %v", wantPath, err)
	}
	_, forwarded, err = Acquire(Options{Dir: dir, Key: "repro", Command: cmd})
	if err != nil || !forwarded {
		t.Fatalf("Acquire secondary: forwarded=%v, err=%v", forwarded, err)
	}

	mu.Lock()
	received := got[0]
	mu.Unlock()
	parsed, ok := ParseOpenCommand(received)
	if !ok || parsed != wantPath {
		t.Errorf("forwarded path corrupted: sent %q, primary received %q (ok=%v)", wantPath, parsed, ok)
	}

	// A client that stops before the line break: "open\t/tmp/foo" of
	// "open\t/tmp/foobar.sql\n".
	conn, err := net.Dial("unix", inst.SocketPath())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	_, _ = io.WriteString(conn, "open\t/tmp/foo")
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	reply, _ := io.ReadAll(conn)
	_ = conn.Close()

	mu.Lock()
	count := len(got)
	var second string
	if count > 1 {
		second = got[1]
	}
	mu.Unlock()
	if count > 1 {
		t.Errorf("primary ran an unterminated command: got %q (reply=%q)", second, string(reply))
	}
}

// TestServeAndCloseConcurrently: Serve racing Close neither races (run
// under -race) nor makes Close fail.
func TestServeAndCloseConcurrently(t *testing.T) {
	for range 50 {
		dir := t.TempDir()
		inst, _, err := Acquire(Options{Dir: dir, Key: "race"})
		if err != nil {
			t.Fatal(err)
		}
		var (
			wg       sync.WaitGroup
			closeErr error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			inst.Serve(func(string) error { return nil })
		}()
		go func() {
			defer wg.Done()
			closeErr = inst.Close()
		}()
		wg.Wait()

		if closeErr != nil {
			t.Fatalf("Close: %v", closeErr)
		}
	}
}

// TestForwardMultipleCommandsSingleConn: Commands reach the primary in
// order over one connection, and an invalid entry is refused before any
// is sent.
func TestForwardMultipleCommandsSingleConn(t *testing.T) {
	dir := t.TempDir()
	inst, forwarded, err := Acquire(Options{Dir: dir, Key: "multi"})
	if err != nil || forwarded {
		t.Fatalf("Acquire primary: forwarded=%v, err=%v", forwarded, err)
	}
	defer func() { _ = inst.Close() }()

	var mu sync.Mutex
	var got []string
	inst.Serve(func(cmd string) error {
		mu.Lock()
		got = append(got, cmd)
		mu.Unlock()
		return nil
	})

	cmd1, err := OpenCommand("/tmp/first query .sql")
	if err != nil {
		t.Fatal(err)
	}
	cmd2, err := OpenCommand("/tmp/second.sql")
	if err != nil {
		t.Fatal(err)
	}

	_, forwarded, err = Acquire(Options{
		Dir:      dir,
		Key:      "multi",
		Command:  CommandNewWindow, // ignored when Commands is non-empty
		Commands: []string{cmd1, cmd2, CommandNewWindow},
	})
	if err != nil || !forwarded {
		t.Fatalf("Acquire multi: forwarded=%v, err=%v", forwarded, err)
	}

	mu.Lock()
	received := slices.Clone(got)
	mu.Unlock()
	want := []string{cmd1, cmd2, CommandNewWindow}
	if !slices.Equal(received, want) {
		t.Fatalf("received = %q, want %q", received, want)
	}

	// Invalid entry in Commands is rejected before connecting.
	if _, _, err := Acquire(Options{Dir: dir, Key: "multi", Commands: []string{cmd1, "bogus"}}); err == nil {
		t.Fatal("expected error for invalid command in Commands")
	}
}

// TestCloseUnblocksQueuedConns: with every worker slot busy, Close returns
// promptly and a connection still queued for a slot runs no command.
func TestCloseUnblocksQueuedConns(t *testing.T) {
	dir := t.TempDir()
	inst, forwarded, err := Acquire(Options{Dir: dir, Key: "sem", IOTimeout: 5 * time.Second})
	if err != nil || forwarded {
		t.Fatalf("Acquire primary: forwarded=%v, err=%v", forwarded, err)
	}

	started := make(chan struct{}, maxConcurrentConns)
	release := make(chan struct{})
	var extraCalls atomic.Int32
	inst.Serve(func(cmd string) error {
		if cmd == CommandNewWindow {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			return nil
		}
		extraCalls.Add(1)
		return nil
	})

	// Occupy all maxConcurrentConns worker slots.
	var conns []net.Conn
	for range maxConcurrentConns {
		c, derr := net.Dial("unix", inst.SocketPath())
		if derr != nil {
			t.Fatalf("dial worker: %v", derr)
		}
		conns = append(conns, c)
		_, _ = io.WriteString(c, CommandNewWindow+"\n")
	}
	for range maxConcurrentConns {
		<-started
	}

	// Open a 5th connection that blocks waiting for sem, then send an open command.
	queued, err := net.Dial("unix", inst.SocketPath())
	if err != nil {
		t.Fatalf("dial queued: %v", err)
	}
	defer func() { _ = queued.Close() }()
	_, _ = io.WriteString(queued, "open\t/tmp/queued.sql\n")
	time.Sleep(20 * time.Millisecond)

	// Close in background; release workers after Close starts so queued conn sees closing.
	closed := make(chan error, 1)
	go func() {
		closed <- inst.Close()
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)
	for _, c := range conns {
		_ = c.Close()
	}

	select {
	case cerr := <-closed:
		if cerr != nil {
			t.Fatalf("Close: %v", cerr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close blocked on queued connection")
	}

	if extraCalls.Load() != 0 {
		t.Fatalf("queued connection ran %d commands during shutdown, want 0", extraCalls.Load())
	}
}

// TestRequirePrivateNamesTheFolderRole: the error names which folder failed
// the check, so a bad /tmp socket folder is not reported as the instance
// folder.
func TestRequirePrivateNamesTheFolderRole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bqui-501")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}

	err = requirePrivate("short socket directory", path, info)
	if err == nil || !strings.HasPrefix(err.Error(), "short socket directory "+path) {
		t.Fatalf("requirePrivate = %v, want an error naming the short socket directory", err)
	}
}
