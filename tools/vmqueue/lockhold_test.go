package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestQueueLockNotInheritedByJobChildren: the slot's lock stays with the
// queue process. A child that leaves the job's process group (an ssh
// connection master, a daemon) does not keep the slot busy after the job;
// a child left in the group keeps the queue waiting until it ends, so the
// slot never shows busy without a recorded holder.
func TestQueueLockNotInheritedByJobChildren(t *testing.T) {
	setsid, err := exec.LookPath("setsid")
	if err != nil {
		t.Skip("needs setsid")
	}

	h := newHarness(t)
	h.file("vm1.health", healthy)
	sp := Spool{Dir: h.lock + ".queue", Lock: h.lock, Default: "mini"}

	readPID := func(name string) int {
		b, rerr := os.ReadFile(filepath.Join(h.fake, name))
		if rerr != nil {
			t.Fatalf("read %s: %v", name, rerr)
		}

		pid, perr := strconv.Atoi(strings.TrimSpace(string(b)))
		if perr != nil {
			t.Fatal(perr)
		}

		t.Cleanup(func() {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		})

		return pid
	}

	// A child in its own session outlives the job.
	pidFile := filepath.Join(h.fake, "detached.pid")
	script := setsid + " sleep 30 </dev/null >/dev/null 2>&1 & echo $! > " + pidFile

	if out, cerr := h.cmd(nil, "vm1", "--", "sh", "-c", script).CombinedOutput(); cerr != nil {
		t.Fatalf("vmqueue: %v\n%s", cerr, out)
	}

	// setsid may fork: wait for the sleep itself.
	_ = readPID("detached.pid")

	if sp.Busy("vm1") {
		t.Errorf("slot busy after the job ended, held by its detached child; status:\n%s", h.status())
	}

	// A child left in the job's group: the queue waits for it.
	script = "sleep 0.5 </dev/null >/dev/null 2>&1 & echo $! > " + filepath.Join(h.fake, "group.pid")
	start := time.Now()

	out, err := h.cmd(nil, "vm1", "--", "sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("vmqueue: %v\n%s", err, out)
	}

	pid := readPID("group.pid")

	if took := time.Since(start); took < 400*time.Millisecond {
		t.Errorf("vmqueue returned after %s, before its group's child ended", took)
	}

	if syscall.Kill(pid, 0) == nil {
		t.Errorf("group child %d still runs after vmqueue returned", pid)
	}

	if sp.Busy("vm1") {
		t.Errorf("slot busy after the job and its group ended")
	}

	if !strings.Contains(string(out), "waiting for the processes it left in its group") {
		t.Errorf("no note about the wait:\n%s", out)
	}
}

// TestQueueKilledEndsItsJob: on Linux a vmqueue killed with SIGKILL takes
// its job down with it (SIGTERM through the parent-death signal), since
// the slot's lock ended with vmqueue and another job may take the slot.
func TestQueueKilledEndsItsJob(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the parent-death signal is Linux's")
	}

	h := newHarness(t)
	h.file("vm1.health", healthy)
	pidFile := filepath.Join(h.fake, "job.pid")

	c := h.cmd(nil, "vm1", "--", "sh", "-c", "echo $$ > "+pidFile+"; exec sleep 60")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}

	pid := 0
	deadline := time.Now().Add(30 * time.Second)

	for pid == 0 && time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}

		time.Sleep(20 * time.Millisecond)
	}

	if pid == 0 {
		_ = c.Process.Kill()
		_ = c.Wait()
		t.Fatal("the job never started")
	}

	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	_ = c.Process.Kill()
	_ = c.Wait()

	deadline = time.Now().Add(10 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	if syscall.Kill(pid, 0) == nil {
		t.Errorf("job %d still runs 10 s after its vmqueue was killed", pid)
	}
}

// TestWaitGroupBoundedAfterSIGKILL: a group that never empties (a zombie
// nobody reaps) keeps the queue waiting until the watcher had to send
// SIGKILL; then the queue frees the slot after killGrace and names what
// was left. Control: before SIGKILL it keeps waiting.
func TestWaitGroupBoundedAfterSIGKILL(t *testing.T) {
	saved := groupAlive
	groupAlive = func(int) bool { return true }

	t.Cleanup(func() { groupAlive = saved })

	var out bytes.Buffer

	q := &queue{out: &out, tm: timings{poll: 5 * time.Millisecond, killGrace: 50 * time.Millisecond}}
	killed := make(chan struct{})
	ret := make(chan struct{})

	go func() {
		q.waitGroup(1<<30, "vm1", killed)
		close(ret)
	}()

	select {
	case <-ret:
		t.Fatal("waitGroup returned while the group lived and no SIGKILL was sent")
	case <-time.After(300 * time.Millisecond):
	}

	close(killed)

	select {
	case <-ret:
	case <-time.After(10 * time.Second):
		t.Fatal("waitGroup still waits 10 s after SIGKILL")
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	if !strings.Contains(out.String(), "freeing vm1 with processes of the job's group left after SIGKILL") {
		t.Errorf("no note about the processes left:\n%s", out.String())
	}
}
