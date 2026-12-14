package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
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
	healthy = "free=4194304\nos=27.0\nvm=1\ngui=1\nws=1\nleft=\n"
	noGUI   = "free=4194304\nos=27.0\nvm=1\ngui=0\nws=0\nleft=\n"
	noWS    = "free=4194304\nos=27.0\nvm=1\ngui=1\nws=0\nleft=\n"
	lowDisk = "free=524288\nos=26.1\nvm=1\ngui=1\nws=1\nleft=\n"
)

type harness struct {
	t         *testing.T
	bin, fake string
	lock      string
}

func newHarness(t *testing.T) *harness {
	t.Helper()

	// The harness builds the queue from its sources with the go command. A
	// test binary copied to a test Mac (make vm-test-all) has neither.
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("needs the go command to build the queue")
	}

	if _, err := os.Stat("main.go"); err != nil {
		t.Skip("needs the package sources to build the queue")
	}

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

// cmdDefault is h.cmd with default host deflt.
func (h *harness) cmdDefault(deflt string, args ...string) *exec.Cmd {
	c := exec.Command(h.bin, append([]string{h.lock, deflt}, args...)...)
	c.Env = append(os.Environ(), "VMQUEUE_FAST=1", "VMQUEUE_REMOTE="+filepath.Join(filepath.Dir(h.fake), "remote.sh"), "FAKE="+h.fake)

	return c
}

func (h *harness) status() string {
	out, _ := h.cmd([]string{"--status"}, "vm1", "vm26").CombinedOutput()

	return string(out)
}

// TestQueueFIFO: four jobs queued behind one busy slot run in the order
// they queued once it frees. The test holds the slot's lock while it
// queues them, one at a time, each after the queue shows the one before.
func TestQueueFIFO(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", healthy)
	h.file("vm9.down", "") // a second slot that never answers: skipped
	order := filepath.Join(h.fake, "order")

	sp := Spool{Dir: h.lock + ".queue", Lock: h.lock, Default: "mini"}

	held, ok, err := sp.TryLock("vm1")
	if err != nil || !ok {
		t.Fatalf("TryLock(vm1): ok=%v err=%v", ok, err)
	}

	var wg sync.WaitGroup

	for i, name := range []string{"a", "b", "c", "d"} {
		c := h.cmd(nil, "vm1", "vm9", "--", "sh", "-c", "echo $0 >> "+order, name)

		wg.Go(func() {
			if out, err := c.CombinedOutput(); err != nil {
				t.Errorf("job %s: %v\n%s", name, err, out)
			}
		})

		for deadline := time.Now().Add(10 * time.Second); len(sp.Queue()) != i+1; {
			if time.Now().After(deadline) {
				_ = held.Close()

				t.Fatalf("job %s not queued: %d tickets, want %d", name, len(sp.Queue()), i+1)
			}

			time.Sleep(5 * time.Millisecond)
		}
	}

	_ = held.Close()

	wg.Wait() // CombinedOutput returns once each job's output pipe closed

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

// TestQueueWedgeRestartsGuest verifies that a guest whose GUI processes run
// but WindowServer fails the 20s probe (ws=0) is restarted and used once up.
func TestQueueWedgeRestartsGuest(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", noWS)
	h.file("vm1.health-after", healthy)
	h.file("vm1.restart-ok", "")

	out, err := h.cmd(nil, "vm1", "--", "echo", "ran").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran VM_HOST=vm1") {
		t.Fatalf("%v\n%s", err, out)
	}

	if want := "WindowServer did not answer within 20s"; !strings.Contains(string(out), want) || !strings.Contains(h.status(), want) {
		t.Errorf("missing %q in output or status:\n%s\n%s", want, out, h.status())
	}

	if !strings.Contains(h.read("calls"), "restart vm1 mini") {
		t.Errorf("calls: %s", h.read("calls"))
	}
}

// TestQueueWedgeMarksDown verifies that repeated ws=0 failures mark a guest
// down after maxRestarts, while the Mini is marked down without restarting.
func TestQueueWedgeMarksDown(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", noWS) // no restart-ok: kickstart fails
	h.file("mini.health", strings.Replace(noWS, "vm=1", "vm=0", 1))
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
	for _, want := range []string{"WindowServer did not answer within 20s", "after 2 failed restarts", "MARKED DOWN", "the Mini is the user's machine"} {
		if !strings.Contains(st+string(out), want) {
			t.Errorf("missing %q:\n%s\n%s", want, out, st)
		}
	}
}

// TestQueueRestartStaysWedged verifies that a guest whose kickstart succeeds
// and brings Finder/Dock up (gui=1) while WindowServer remains wedged (ws=0)
// does not reset Restarts or loop forever, and is marked down after maxRestarts.
func TestQueueRestartStaysWedged(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", noWS)
	h.file("vm1.health-after", noWS)
	h.file("vm1.restart-ok", "")
	h.file("vm26.health", healthy)

	out, err := h.cmd(nil, "vm1", "vm26", "--", "echo", "ran").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran VM_HOST=vm26") {
		t.Fatalf("%v\n%s", err, out)
	}

	calls := h.read("calls")
	if strings.Count(calls, "restart vm1") != 2 {
		t.Errorf("calls (want 2 restarts):\n%s", calls)
	}

	st := h.status()
	for _, want := range []string{"WindowServer did not answer within 20s", "after 2 failed restarts", "MARKED DOWN", "WINDOWSERVER WEDGED"} {
		if !strings.Contains(st+string(out), want) {
			t.Errorf("missing %q:\n%s\n%s", want, out, st)
		}
	}
}

func TestHealthScriptTimeoutBound(t *testing.T) {
	if !strings.Contains(healthScript, "sleep 20") {
		t.Errorf("healthScript missing 20s timeout bound")
	}
}

// TestQueuePreWSCachedHostInfo verifies backward compatibility with shared
// LOCK.queue/host-*.json entries written by worktrees without the ws field.
func TestQueuePreWSCachedHostInfo(t *testing.T) {
	h := newHarness(t)
	h.file("mini.health", strings.Replace(healthy, "vm=1", "vm=0", 1))
	h.file("vm1.health", healthy)

	qdir := h.lock + ".queue"
	if err := os.MkdirAll(qdir, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	preMini := `{"os":"27.0","vm":false,"freeMB":50000,"gui":true,"at":"` + now + `"}`
	preVM1 := `{"os":"27.0","vm":true,"freeMB":4096,"gui":true,"at":"` + now + `"}`

	if err := os.WriteFile(filepath.Join(qdir, "host-mini.json"), []byte(preMini), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(qdir, "host-vm1.json"), []byte(preVM1), 0o644); err != nil {
		t.Fatal(err)
	}

	stBefore, err := exec.Command(h.bin, "--status", h.lock, "mini", "mini", "vm1").CombinedOutput()
	if err != nil || strings.Contains(string(stBefore), "WINDOWSERVER WEDGED") {
		t.Fatalf("pre-ws cache shown as wedged:\n%s", stBefore)
	}

	// Run without VMQUEUE_FAST so the 1-minute healthTTL is active.
	c := exec.Command(h.bin, h.lock, "mini", "mini", "vm1", "--", "echo", "ran")
	c.Env = append(os.Environ(), "VMQUEUE_REMOTE="+filepath.Join(filepath.Dir(h.fake), "remote.sh"), "FAKE="+h.fake)

	out, err := c.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran VM_HOST=mini") {
		t.Fatalf("job did not use healthy mini (%v):\n%s", err, out)
	}

	calls := h.read("calls")
	if strings.Contains(calls, "restart") || strings.Contains(string(out), "marked down") {
		t.Errorf("unexpected restart or mark-down:\ncalls:\n%s\nout:\n%s", calls, out)
	}
}

// TestQueueBareMetalMiniViaAlias: a slot that is bare metal but not the
// default host is the Mini under a second lock file. The job stops with
// the reason and never runs, restarts or cleans there, also when the
// alias stops answering after a good probe; a guest that stops answering
// is still restarted.
func TestQueueBareMetalMiniViaAlias(t *testing.T) {
	const mini = "owl@mac.home.arpa"

	h := newHarness(t)
	h.file("mac.health", strings.Replace(healthy, "vm=1", "vm=0", 1))
	h.file("vm1.health", healthy)

	out, err := h.cmdDefault(mini, "mac", "vm1", "--", "echo", "ran").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "mac is a bare-metal Mac") || strings.Contains(string(out), "ran VM_HOST") {
		t.Errorf("healthy alias: %v\n%s", err, out)
	}

	// The good probe is cached; ssh now fails. Refused from the cache,
	// without a probe or a restart.
	h.file("mac.down", "")
	before := h.read("calls")

	out, err = h.cmdDefault(mini, "mac", "vm1", "--", "echo", "ran").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "mac is a bare-metal Mac") {
		t.Errorf("alias after an ssh failure: %v\n%s", err, out)
	}

	if calls := strings.TrimPrefix(h.read("calls"), before); strings.Contains(calls, "mac") {
		t.Errorf("alias probed or restarted:\n%s", calls)
	}

	// Control: a guest whose good probe is cached and that stops
	// answering is restarted and used.
	h2 := newHarness(t)
	h2.file("vm1.health", healthy)

	out, err = h2.cmdDefault(mini, "vm1", "--", "true").CombinedOutput()
	if err != nil {
		t.Fatalf("warm-up: %v\n%s", err, out)
	}

	h2.file("vm1.down", "")
	h2.file("vm1.health-after", healthy)
	h2.file("vm1.restart-ok", "")

	out, err = h2.cmdDefault(mini, "vm1", "--", "echo", "ran").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran VM_HOST=vm1") || !strings.Contains(h2.read("calls"), "restart vm1 "+mini) {
		t.Errorf("guest after an ssh failure: %v\n%s\ncalls:\n%s", err, out, h2.read("calls"))
	}
}

// TestQueueDefaultHostIsTheMini: a default host whose probe finds a guest
// would take the Mini's lock file; the job stops with the reason, before
// any restart, mark or run. The real Mini as default runs.
func TestQueueDefaultHostIsTheMini(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", noGUI)
	h.file("vm26.health", healthy)

	out, err := h.cmdDefault("vm1", "vm1", "vm26", "--", "echo", "ran").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "DEFAULT_HOST vm1 is a macOS guest") || strings.Contains(string(out), "ran VM_HOST") {
		t.Errorf("guest as default host: %v\n%s", err, out)
	}

	if calls := h.read("calls"); strings.Contains(calls, "restart") || strings.Contains(h.status(), "MARKED DOWN") {
		t.Errorf("restart or mark-down:\n%s", calls)
	}

	h2 := newHarness(t)
	h2.file("mini.health", strings.Replace(healthy, "vm=1", "vm=0", 1))

	if out, err := h2.cmd(nil, "mini", "--", "echo", "ran").CombinedOutput(); err != nil || !strings.Contains(string(out), "ran VM_HOST=mini") {
		t.Errorf("the Mini as default host: %v\n%s", err, out)
	}
}

// makeIn runs make with args in the repository root, without the
// caller's VM_* and MAKE* settings. Dry runs only of targets without
// $(MAKE) in their recipes: make runs those lines even under -n.
func makeIn(t *testing.T, args ...string) (string, error) {
	t.Helper()

	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("no make")
	}

	if _, err := os.Stat("../../Makefile"); err != nil {
		t.Skip("needs the repository's Makefile")
	}

	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	env := []string{"MAKEFLAGS=", "MAKELEVEL="}

	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "VM_") && !strings.HasPrefix(kv, "MAKE") {
			env = append(env, kv)
		}
	}

	c := exec.Command("make", append([]string{"-s", "--no-print-directory"}, args...)...)
	c.Dir = root
	c.Env = env
	out, err := c.CombinedOutput()

	return string(out), err
}

// TestMakeQueueDefaultIsVMMini: the queue's default host, whose lock is
// the plain lock file, is VM_MINI whatever VM_HOST says, in every
// vmslot.sh call of the Makefile.
func TestMakeQueueDefaultIsVMMini(t *testing.T) {
	if out, err := makeIn(t, "-n", "vm-queue", "VM_HOST=bqui-vm26", "VM_SLOTS=h1 h2"); err != nil || !strings.Contains(out, "'owl@mac.home.arpa' h1 h2") {
		t.Errorf("vm-queue with VM_HOST=bqui-vm26: %v\n%s", err, out)
	}

	if out, err := makeIn(t, "-n", "vm-queue", "VM_MINI=other", "VM_SLOTS=h1 h2"); err != nil || !strings.Contains(out, "'other' h1 h2") {
		t.Errorf("vm-queue with VM_MINI=other: %v\n%s", err, out)
	}

	// The other targets would queue real jobs under make -n, so their
	// recipes are checked as text.
	mk, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}

	calls := 0

	for line := range strings.SplitSeq(string(mk), "\n") {
		if !strings.Contains(line, "tools/vmslot.sh ") || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}

		calls++

		if !strings.Contains(line, "'$(VM_MINI)' $(VM_SLOTS)") || strings.Contains(line, "'$(VM_HOST)'") {
			t.Errorf("vmslot.sh call without DEFAULT_HOST $(VM_MINI): %s", line)
		}
	}

	if calls < 7 {
		t.Errorf("found %d vmslot.sh calls in the Makefile, want at least 7", calls)
	}
}

// TestQueueLeftoverSurvivesRestartBounded verifies that a guest whose leftover
// process survives kickstart does not loop infinitely and marks down after maxRestarts.
func TestQueueLeftoverSurvivesRestartBounded(t *testing.T) {
	h := newHarness(t)
	withLeftover := "free=4194304\nos=27.0\nvm=1\ngui=1\nws=1\nleft=123 /bqui-dev-x/bqui.app/Contents/MacOS/bqui;\n"
	h.file("vm1.health", withLeftover)
	h.file("vm1.health-after", withLeftover)
	h.file("vm1.restart-ok", "")
	h.file("vm26.health", healthy)

	out, err := h.cmd(nil, "vm1", "vm26", "--", "echo", "ran").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran VM_HOST=vm26") {
		t.Fatalf("%v\n%s", err, out)
	}

	if got := strings.Count(h.read("calls"), "restart vm1"); got != maxRestarts {
		t.Errorf("restart vm1 count = %d, want %d\ncalls:\n%s", got, maxRestarts, h.read("calls"))
	}
}

// TestQueueAllDuplicateHosts: --all holds each lock file once, so a host
// named twice, or two names with one lock file, never make the job wait
// on itself; distinct hosts are all held.
func TestQueueAllDuplicateHosts(t *testing.T) {
	for _, hosts := range [][]string{{"vm1", "vm1"}, {"vm/1", "vm_1"}} {
		h := newHarness(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)

		c := h.cmd([]string{"--all"}, append(hosts, "--", "echo", "ran")...)
		cc := exec.CommandContext(ctx, c.Path, c.Args[1:]...)
		cc.Env = c.Env

		out, err := cc.CombinedOutput()

		cancel()

		if err != nil || !strings.Contains(string(out), "ran") {
			t.Errorf("--all %v: %v\n%s", hosts, err, out)
		}
	}

	h := newHarness(t)
	sp := Spool{Dir: h.lock + ".queue", Lock: h.lock, Default: "mini"}
	held := filepath.Join(h.fake, "held")

	c := h.cmd([]string{"--all"}, "vm1", "vm2", "--", "sh", "-c", "touch "+held+"; sleep 1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(held); err == nil {
			break
		}

		time.Sleep(10 * time.Millisecond)
	}

	if !sp.Busy("vm1") || !sp.Busy("vm2") {
		t.Errorf("--all vm1 vm2 does not hold both: vm1 %v, vm2 %v", sp.Busy("vm1"), sp.Busy("vm2"))
	}

	_ = c.Wait()
}

// TestQueueStuckJobSparesUserFolder: a stuck job whose folder is the
// user's own ~/bqui-dev leaves the Mini's processes alone; on a guest,
// that folder is only the job's and its processes end.
func TestQueueStuckJobSparesUserFolder(t *testing.T) {
	h := newHarness(t)
	h.file("mini.health", strings.Replace(healthy, "vm=1", "vm=0", 1))
	h.file("vm1.health", healthy)

	out, _ := h.cmd([]string{"-idle", "300ms", "-remote-dir", userDir}, "mini", "--", "sh", "-c", "echo start; sleep 30").CombinedOutput()
	if strings.Contains(h.read("calls"), "kill mini") || !strings.Contains(string(out), "left running") {
		t.Errorf("Mini:\n%s\ncalls:\n%s", out, h.read("calls"))
	}

	out, _ = h.cmd([]string{"-idle", "300ms", "-remote-dir", userDir}, "vm1", "--", "sh", "-c", "echo start; sleep 30").CombinedOutput()
	if !strings.Contains(h.read("calls"), "kill vm1 "+userDir) {
		t.Errorf("guest:\n%s\ncalls:\n%s", out, h.read("calls"))
	}
}

// TestKillScriptMatchesOnlyItsFolder runs killScript here against stand-in
// processes under a temporary HOME: folder "dev" or "qui-dev" ends no app
// of ~/bqui-dev, and bqui-dev-x ends only its own app, not that of
// ~/old/bqui-dev-x. Ended processes are judged by the PIDs the script
// prints: a killed child stays a zombie until reaped and still answers
// signal 0.
func TestKillScriptMatchesOnlyItsFolder(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("needs ps, awk and bash")
	}

	home := t.TempDir()

	// The stand-ins sleep far longer than the test can take on a loaded
	// host (runs of 43-88 s were seen): one that ended by itself would look
	// like one the script ended. Cleanup kills them.
	app := func(dir string) string {
		c := exec.Command("bash", "-c", `exec -a "$0" sleep 3600`, filepath.Join(home, dir, "bqui.app/Contents/MacOS/bqui"))
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })

		return strconv.Itoa(c.Process.Pid)
	}

	user, own, nested := app("bqui-dev"), app("bqui-dev-x"), app("old/bqui-dev-x")

	// Wait until bash has exec'd: the stand-ins then show their app path.
	// A stand-in that never does fails the test here, rather than making
	// the checks below pass or fail for the wrong reason.
	deadline := time.Now().Add(2 * time.Minute)
	for _, pid := range []string{user, own, nested} {
		for {
			out, _ := exec.Command("ps", "-o", "command=", "-p", pid).Output()
			if strings.HasPrefix(string(out), home) {
				break
			}

			if time.Now().After(deadline) {
				t.Fatalf("stand-in %s never showed its app path: %q", pid, out)
			}

			time.Sleep(20 * time.Millisecond)
		}
	}

	kill := func(dir string) []string {
		c := exec.Command("bash", "-s", "--", dir)
		c.Stdin = strings.NewReader(killScript)
		c.Env = append(os.Environ(), "HOME="+home)

		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("killScript %s: %v\n%s", dir, err, out)
		}

		s := strings.TrimSpace(string(out))
		if !strings.HasPrefix(s, "ended:") {
			t.Fatalf("killScript %s: %q", dir, s)
		}

		return strings.Fields(strings.TrimPrefix(s, "ended:"))
	}

	for _, dir := range []string{"dev", "qui-dev"} {
		if got := kill(dir); len(got) != 0 {
			t.Errorf("folder %s ended %v (the ~/bqui-dev app is %s)", dir, got, user)
		}
	}

	if got := kill("bqui-dev-x"); !slices.Equal(got, []string{own}) {
		t.Errorf("folder bqui-dev-x ended %v, want only its own app %s", got, own)
	}
}

// TestSpoolLockOrder: an --all job takes the default host's lock first,
// also when its hosts leave it out, then the others by lock file, each
// file once, whatever order the hosts come in.
func TestSpoolLockOrder(t *testing.T) {
	sp := Spool{Dir: "/q/lk.queue", Lock: "/q/lk", Default: "mini"}

	for _, c := range []struct {
		hosts, want []string
	}{
		{[]string{"vm26", "vm1"}, []string{"mini", "vm1", "vm26"}},
		{[]string{"vm1", "mini", "vm26"}, []string{"mini", "vm1", "vm26"}},
		{[]string{"vm1", "vm1"}, []string{"mini", "vm1"}},
		{[]string{"vm/1", "vm_1"}, []string{"mini", "vm/1"}},
		{[]string{"mini"}, []string{"mini"}},
	} {
		if got := sp.lockOrder(c.hosts); !slices.Equal(got, c.want) {
			t.Errorf("lockOrder(%v) = %v, want %v", c.hosts, got, c.want)
		}
	}
}

// TestQueueAllHoldsTheMini: an --all job whose hosts leave the Mini out
// (VM_SLOTS=bqui-vm1 make vm-screen) still runs on the Mini, so it waits
// for the Mini's lock and holds it while it runs.
func TestQueueAllHoldsTheMini(t *testing.T) {
	h := newHarness(t)
	sp := Spool{Dir: h.lock + ".queue", Lock: h.lock, Default: "mini"}
	held := filepath.Join(h.fake, "held")

	mini, ok, err := sp.TryLock("mini")
	if err != nil || !ok {
		t.Fatalf("lock the Mini: %v %v", ok, err)
	}

	c := h.cmd([]string{"--all"}, "vm1", "--", "sh", "-c", "touch "+held+"; sleep 1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}

	time.Sleep(700 * time.Millisecond)

	if _, err := os.Stat(held); err == nil {
		t.Errorf("--all vm1 ran while another job held the Mini")
	}

	_ = mini.Close()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(held); err == nil {
			break
		}

		time.Sleep(10 * time.Millisecond)
	}

	if !sp.Busy("mini") || !sp.Busy("vm1") {
		t.Errorf("--all vm1 does not hold the Mini and vm1: mini %v, vm1 %v", sp.Busy("mini"), sp.Busy("vm1"))
	}

	if err := c.Wait(); err != nil {
		t.Errorf("--all vm1: %v", err)
	}
}

// TestMakeOpenWatchdogEndsOnlyItsApp runs the Makefile's open -W
// watchdog (VM_OPEN_RUN, timed out after 1 s) here, under a temporary
// HOME, against stand-in apps of ~/bqui-dev, ~/bqui-dev-x and
// ~/old/bqui-dev-x, in bash and in zsh (the Mac's login shell, which
// does not split unquoted variables). On bare metal, as here, VM_DIR
// bqui-dev ends no app: it is the user's folder on the Mini. VM_DIR
// bqui-dev-x ends its own app only.
func TestMakeOpenWatchdogEndsOnlyItsApp(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("needs ps, awk and a POSIX shell")
	}

	if b, err := exec.Command("sysctl", "-n", "kern.hv_vmm_present").Output(); err == nil && strings.TrimSpace(string(b)) == "1" {
		t.Skip("runs on bare metal only: in a macOS guest ~/bqui-dev is a job folder")
	}

	for _, shell := range []string{"bash", "zsh"} {
		if _, err := exec.LookPath(shell); err != nil {
			t.Logf("no %s", shell)

			continue
		}

		t.Run(shell, func(t *testing.T) {
			home := t.TempDir()
			app := func(dir string) <-chan struct{} {
				c := exec.Command("bash", "-c", `exec -a "$0" sleep 30`, filepath.Join(home, dir, "bqui.app/Contents/MacOS/bqui"))
				if err := c.Start(); err != nil {
					t.Fatal(err)
				}

				done := make(chan struct{})

				go func() { _ = c.Wait(); close(done) }()

				t.Cleanup(func() { _ = c.Process.Kill(); <-done })

				return done
			}
			ended := func(done <-chan struct{}) bool {
				select {
				case <-done:
					return true
				case <-time.After(500 * time.Millisecond):
					return false
				}
			}

			user, own, nested := app("bqui-dev"), app("bqui-dev-x"), app("old/bqui-dev-x")
			time.Sleep(300 * time.Millisecond)

			run := func(dir string) string {
				script, err := makeIn(t, "--eval", `print-open-run: ; @printf '%s\n' '$(call VM_OPEN_RUN,1,sleep 30)'`, "print-open-run", "VM_DIR="+dir)
				if err != nil {
					t.Fatalf("expand VM_OPEN_RUN: %v\n%s", err, script)
				}

				if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
					t.Fatal(err)
				}

				// Bounded: a watchdog that ends its own shell leaves the
				// stand-in "open" holding the output pipe for 30 s.
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				c := exec.CommandContext(ctx, shell, "-c", script)
				c.Dir = home
				c.Env = append(os.Environ(), "HOME="+home)
				c.WaitDelay = time.Second

				out, _ := c.CombinedOutput()

				return string(out)
			}

			if out := run("bqui-dev"); ended(user) || ended(own) || ended(nested) || !strings.Contains(out, "left running") {
				t.Errorf("VM_DIR bqui-dev ended an app or said nothing:\n%s", out)
			}

			out := run("bqui-dev-x")
			if !ended(own) {
				t.Errorf("VM_DIR bqui-dev-x left its own app running:\n%s", out)
			}

			if ended(user) || ended(nested) {
				t.Errorf("VM_DIR bqui-dev-x ended another folder's app (~/bqui-dev %v, ~/old/bqui-dev-x %v):\n%s", ended(user), ended(nested), out)
			}
		})
	}
}

// syncBuf is a strings.Builder for output written by another process's
// pipes while the test reads it.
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

// A --all job waiting for a busy slot's lock ends on SIGTERM and takes its
// ticket off the queue, so it does not hold up jobs for free slots.
func TestQueueAllEndsOnSignalWhileWaiting(t *testing.T) {
	h := newHarness(t)
	h.file("vm1.health", healthy)
	h.file("vm2.health", healthy)

	// vm1 is busy (the test holds its lock); vm2 is free.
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

	for deadline := time.Now().Add(10 * time.Second); len(sp.Queue()) != 1 || !strings.Contains(out.String(), "waiting for test Mac vm1"); {
		if time.Now().After(deadline) {
			_ = allCmd.Process.Kill()
			_ = allCmd.Wait()

			t.Fatalf("the --all job did not wait for vm1: %d tickets, output:\n%s", len(sp.Queue()), out.String())
		}

		time.Sleep(5 * time.Millisecond)
	}

	if err := allCmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	exited := make(chan error, 1)

	go func() { exited <- allCmd.Wait() }()

	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		queued := sp.Queue()
		_ = allCmd.Process.Signal(os.Kill)
		<-exited

		for _, tk := range queued {
			sp.Dequeue(tk.ID)
		}

		t.Fatalf("the --all job ignored SIGTERM while waiting for vm1, with %d ticket(s) queued", len(queued))
	}

	if q := sp.Queue(); len(q) != 0 {
		t.Errorf("%d ticket(s) left after the --all job ended", len(q))
	}
}
