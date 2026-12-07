package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRemote stands in for ssh (VMQUEUE_REMOTE): host H's health is the
// file H.health in $FAKE; "restart" appends to calls and, when
// H.restart-ok exists, replaces the health with H.health-after; "clean"
// replaces it with H.health-cleaned when that exists.
const fakeRemote = `#!/bin/sh
op=$1 h=$2
echo "$op $h $3" >> "$FAKE/calls"
case $op in
health) [ -f "$FAKE/$h.down" ] && { echo "ssh: connect: refused"; exit 255; }; cat "$FAKE/$h.health" ;;
restart) [ -f "$FAKE/$h.restart-ok" ] || { echo "kickstart failed"; exit 1; }; cp "$FAKE/$h.health-after" "$FAKE/$h.health"; rm -f "$FAKE/$h.down" ;;
clean) [ -f "$FAKE/$h.health-cleaned" ] && cp "$FAKE/$h.health-cleaned" "$FAKE/$h.health"; echo "removed bqui-dev-old 2G" ;;
kill) echo "ended: 4242" ;;
esac
`

const (
	healthy = "free=4194304\nos=27.0\nvm=1\ngui=1\nleft=\n"
	noGUI   = "free=4194304\nos=27.0\nvm=1\ngui=0\nleft=\n"
	lowDisk = "free=524288\nos=26.1\nvm=1\ngui=1\nleft=\n"
)

type harness struct {
	t         *testing.T
	bin, fake string
	lock      string
}

func newHarness(t *testing.T) *harness {
	t.Helper()

	dir := t.TempDir()
	bin := filepath.Join(dir, "vmqueue")

	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	fake := filepath.Join(dir, "fake")
	if err := os.MkdirAll(fake, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "remote.sh"), []byte(fakeRemote), 0o755); err != nil {
		t.Fatal(err)
	}

	return &harness{t: t, bin: bin, fake: fake, lock: filepath.Join(dir, "lk")}
}

func (h *harness) file(name, content string) {
	h.t.Helper()

	if err := os.WriteFile(filepath.Join(h.fake, name), []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(h.fake, name))

	return string(b)
}

// cmd is a vmqueue run with default host mini: flags, then hosts, "--"
// and the command.
func (h *harness) cmd(flags []string, args ...string) *exec.Cmd {
	c := exec.Command(h.bin, append(append(flags, h.lock, "mini"), args...)...)
	c.Env = append(os.Environ(), "VMQUEUE_FAST=1", "VMQUEUE_REMOTE="+filepath.Join(filepath.Dir(h.fake), "remote.sh"), "FAKE="+h.fake)

	return c
}

func (h *harness) status() string {
	out, _ := h.cmd([]string{"--status"}, "vm1", "vm26").CombinedOutput()

	return string(out)
}

// TestQueueFIFO: three jobs on one free slot run in the order they queued.
func TestQueueFIFO(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", healthy)
	order := filepath.Join(h.fake, "order")

	var wg sync.WaitGroup

	for i, name := range []string{"a", "b", "c", "d"} {
		c := h.cmd(nil, "vm1", "vm9", "--", "sh", "-c", "echo $0 >> "+order+"; sleep 0.3", name)
		h.file("vm9.down", "") // a second slot that never answers: skipped

		wg.Go(func() {
			if out, err := c.CombinedOutput(); err != nil {
				t.Errorf("job %s: %v\n%s", name, err, out)
			}
		})

		time.Sleep(time.Duration(100+i) * time.Millisecond)
	}

	wg.Wait()

	if got := h.read("order"); got != "a\nb\nc\nd\n" {
		t.Errorf("order %q", got)
	}
}

// TestQueueRestartsGuest: a guest without a desktop is restarted, checked
// again and used; the action shows in the job's output and the status.
func TestQueueRestartsGuest(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", noGUI)
	h.file("vm1.health-after", healthy)
	h.file("vm1.restart-ok", "")

	out, err := h.cmd(nil, "vm1", "--", "echo", "ran").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran VM_HOST=vm1") {
		t.Fatalf("%v\n%s", err, out)
	}

	for _, want := range []string{"restarting the guest: it has no desktop session", "restarted; ssh and desktop up"} {
		if !strings.Contains(string(out), want) || !strings.Contains(h.status(), want) {
			t.Errorf("missing %q in output or status:\n%s\n%s", want, out, h.status())
		}
	}

	if !strings.Contains(h.read("calls"), "restart vm1 mini") {
		t.Errorf("calls: %s", h.read("calls"))
	}
}

// TestQueueMarksDown: two failed restarts mark the guest down and the job
// runs on the other slot; the Mini is never restarted.
func TestQueueMarksDown(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", noGUI) // no restart-ok: kickstart fails
	h.file("mini.health", strings.Replace(noGUI, "vm=1", "vm=0", 1))
	h.file("vm26.health", healthy)

	out, err := h.cmd(nil, "vm1", "mini", "vm26", "--", "echo", "ran").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran VM_HOST=vm26") {
		t.Fatalf("%v\n%s", err, out)
	}

	calls := h.read("calls")
	if strings.Count(calls, "restart vm1") != 2 || strings.Contains(calls, "restart mini") {
		t.Errorf("calls:\n%s", calls)
	}

	st := h.status()
	for _, want := range []string{"vm1: marked down for 30m0s", "after 2 failed restarts", "MARKED DOWN", "the Mini is the user's machine"} {
		if !strings.Contains(st+string(out), want) {
			t.Errorf("missing %q:\n%s\n%s", want, out, st)
		}
	}

	// The next job skips the down guest without checking it again.
	before := strings.Count(h.read("calls"), "vm1")

	if out, err := h.cmd(nil, "vm1", "vm26", "--", "echo", "again").CombinedOutput(); err != nil || !strings.Contains(string(out), "again VM_HOST=vm26") {
		t.Fatalf("%v\n%s", err, out)
	}

	if strings.Count(h.read("calls"), "vm1") != before {
		t.Errorf("down slot checked again:\n%s", h.read("calls"))
	}
}

// TestQueueDisk: a guest low on disk is cleaned once; still low, the job
// moves on; with room after the clean-up, it runs there.
func TestQueueDisk(t *testing.T) {
	h := newHarness(t)
	h.file("vm26.health", lowDisk)
	h.file("vm1.health", healthy)

	out, err := h.cmd([]string{"-disk", "1024"}, "vm26", "vm1", "--", "echo", "ran").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran VM_HOST=vm1") || !strings.Contains(string(out), "512 MB free, the job needs 1024 MB") {
		t.Fatalf("%v\n%s", err, out)
	}

	if strings.Count(h.read("calls"), "clean vm26") != 1 {
		t.Errorf("calls:\n%s", h.read("calls"))
	}

	h2 := newHarness(t)
	h2.file("vm26.health", lowDisk)
	h2.file("vm26.health-cleaned", healthy)

	out, err = h2.cmd([]string{"-disk", "1024"}, "vm26", "--", "echo", "ran").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran VM_HOST=vm26") || !strings.Contains(string(out), "clean-up: removed bqui-dev-old") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// TestQueueStuckJob: a job that goes quiet is ended, with its processes on
// the slot, and the slot's health is checked again before reuse.
func TestQueueStuckJob(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", healthy)

	start := time.Now()

	out, err := h.cmd([]string{"-idle", "300ms", "-remote-dir", "bqui-dev-x"}, "vm1", "--", "sh", "-c", "echo start; sleep 30").CombinedOutput()
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("stuck job not ended: %v after %s\n%s", err, time.Since(start), out)
	}

	if !strings.Contains(string(out), "ended a stuck job: it printed nothing for 300ms") ||
		!strings.Contains(h.read("calls"), "kill vm1 bqui-dev-x") {
		t.Errorf("output:\n%s\ncalls:\n%s", out, h.read("calls"))
	}

	if _, err := os.Stat(h.lock + ".queue/host-vm1.json"); !os.IsNotExist(err) {
		t.Error("the slot's cached health survived the stuck job")
	}

	// Exit status passes through.
	c := h.cmd(nil, "vm1", "--", "sh", "-c", "exit 3")

	var buf bytes.Buffer

	c.Stdout = &buf
	if err := c.Run(); c.ProcessState.ExitCode() != 3 {
		t.Errorf("exit status %v (%v)", c.ProcessState.ExitCode(), err)
	}
}
