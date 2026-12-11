package main

import (
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// S5-10: vmqueue --all blocks in syscall.Flock (LockWait) after registering
// signal.Notify(SIGINT, SIGTERM, SIGHUP) without draining sigs, so SIGTERM and
// SIGINT are swallowed by SA_RESTART: the process refuses to exit, leaves its
// --all ticket at index 0 of LOCK.queue, and starves jobs on free slots.
func TestReproVMQueueRunAllIgnoresSignalsAndBlocksQueue(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", healthy)
	h.file("vm2.health", healthy)

	// Hold vm1's lock to simulate an active run on vm1 while vm2 is free.
	sp := Spool{Dir: h.lock + ".queue", Lock: h.lock, Default: "mini"}
	held, ok, err := sp.TryLock("vm1")
	if err != nil || !ok {
		t.Fatalf("TryLock(vm1): ok=%v err=%v", ok, err)
	}
	defer func() { _ = held.Close() }()

	allCmd := h.cmd([]string{"--all"}, "vm1", "vm2", "--", "echo", "all-done")
	var out syncBuf
	allCmd.Stdout = &out
	allCmd.Stderr = &out
	if err := allCmd.Start(); err != nil {
		t.Fatal(err)
	}

	// Wait until vmqueue --all enters runAll and blocks on vm1's lock.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(sp.Queue()) == 1 && strings.Contains(out.String(), "waiting for test Mac vm1") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Send SIGTERM (or Ctrl-C SIGINT) to cancel the waiting --all job.
	if err := allCmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	exited := make(chan error, 1)
	go func() { exited <- allCmd.Wait() }()

	select {
	case <-exited:
		// Exited cleanly on SIGTERM as expected.
	case <-time.After(600 * time.Millisecond):
		// Verify that its --all ticket is STILL in LOCK.queue blocking vm2!
		queued := sp.Queue()
		_ = allCmd.Process.Signal(os.Kill)
		<-exited
		sp.Dequeue(queued[0].ID)
		t.Errorf("vmqueue --all ignored SIGTERM while waiting in LockWait(vm1) and left %d --all ticket(s) at head of queue blocking free slot vm2",
			len(queued))
	}
}
