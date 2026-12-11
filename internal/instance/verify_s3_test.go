//go:build unix

package instance

import (
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRepro_TrailingSpacePathAndUnterminatedEOF(t *testing.T) {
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

	// 1. Secondary forwards a valid macOS/Linux path ending with a trailing space.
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

	// 2. Client crashes mid-write before sending '\n' (partial path at EOF).
	conn, err := net.Dial("unix", inst.SocketPath())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	// Intended to write "open\t/tmp/foobar.sql\n", died after "open\t/tmp/foo" (no '\n').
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
		t.Errorf("primary executed truncated command without newline delimiter: got %q (reply=%q)", second, string(reply))
	}
}

func TestRepro_ConcurrentServeAndCloseDataRace(t *testing.T) {
	for range 50 {
		dir := t.TempDir()
		inst, _, err := Acquire(Options{Dir: dir, Key: "race"})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			inst.Serve(func(string) error { return nil })
		}()
		go func() {
			defer wg.Done()
			_ = inst.Close()
		}()
		wg.Wait()
	}
}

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
