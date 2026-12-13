// Command vmqueue runs jobs on bqui's test Macs through one FIFO queue
// with a consumer per slot. tools/vmslot.sh builds and runs it.
//
// Usage:
//
//	vmqueue [flags] [--all] LOCK DEFAULT_HOST HOST... -- COMMAND...
//	vmqueue --status LOCK DEFAULT_HOST HOST...
//
// A job writes a ticket in LOCK.queue and starts when it is the oldest
// ticket that some free slot fits; COMMAND then runs with VM_HOST=<host>
// appended, holding that slot's lock file (LOCK for DEFAULT_HOST, the
// Mini; LOCK.<host> for the others). DEFAULT_HOST must be the Mini
// itself: a job stops with an error when a probe finds DEFAULT_HOST to
// be a guest, or another HOST to be bare metal (the Mini under a second
// name). -need restricts the slots: "mini",
// macos<N> or a host; without it any HOST will do.
//
// Before a slot takes a job, the job checks the slot's health (cached for
// a minute): ssh answers, the desktop session runs, the home has -disk MB
// free and no bqui or test process of a dead job runs. A broken guest is
// restarted through its LaunchAgent local.bqui.<host> on the Mini (twice
// at most, then marked down for 30 minutes); a guest low on disk loses
// its stale ~/bqui-dev-* copies first. The Mini is never restarted or
// cleaned: when broken it is marked down with a message for the user.
//
// A job that runs past -timeout or prints nothing for -idle is ended:
// its own local process group and, with -remote-dir, the processes of
// that folder on its slot; the slot is checked again before reuse. With
// --all the job waits until it is the oldest ticket, then holds
// DEFAULT_HOST and every HOST at once and runs COMMAND unchanged.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// timings are the queue's intervals; VMQUEUE_FAST=1 shrinks them for tests.
type timings struct {
	poll, log, healthTTL, infoTTL, restartWait, restartPoll, killGrace time.Duration
}

func defaultTimings() timings {
	if os.Getenv("VMQUEUE_FAST") == "1" {
		return timings{20 * time.Millisecond, time.Second, 0, time.Hour, 500 * time.Millisecond, 20 * time.Millisecond, 200 * time.Millisecond}
	}

	return timings{time.Second, 5 * time.Minute, time.Minute, time.Hour, 5 * time.Minute, 5 * time.Second, 10 * time.Second}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout))
}

type options struct {
	cwd, need, remoteDir string
	disk                 int
	timeout, idle        time.Duration
	all, status          bool
	lock, deflt          string
	hosts                []string
	command              []string
}

const usage = "usage: vmslot.sh [--need NEED] [--disk MB] [--all] LOCK DEFAULT_HOST HOST... -- COMMAND [ARG]; vmslot.sh --status LOCK DEFAULT_HOST HOST [HOST]"

func parse(args []string) (options, error) {
	var o options

	fs := flag.NewFlagSet("vmqueue", flag.ContinueOnError)
	fs.StringVar(&o.cwd, "cwd", "", "folder COMMAND runs in (default: the current one)")
	fs.StringVar(&o.need, "need", os.Getenv("VM_NEED"), "slot requirement: mini, macos<N> or a host")
	fs.IntVar(&o.disk, "disk", 0, "free MB the job needs in the slot's home")
	fs.DurationVar(&o.timeout, "timeout", 2*time.Hour, "end the job after this long (0: never)")
	fs.DurationVar(&o.idle, "idle", 30*time.Minute, "end the job after this long without output (0: never)")
	fs.StringVar(&o.remoteDir, "remote-dir", "", "the job's folder on the slot (VM_DIR), whose processes a stuck job's end kills")
	fs.BoolVar(&o.all, "all", false, "hold every slot at once")
	fs.BoolVar(&o.status, "status", false, "print the slots, the queue and the last events")
	rmSelf := fs.Bool("rm-self", false, "remove this executable's file (a per-call build) once running")

	if err := fs.Parse(args); err != nil {
		return o, err
	}

	if *rmSelf {
		if exe, err := os.Executable(); err == nil {
			_ = os.Remove(exe)
		}
	}

	rest := fs.Args()
	if len(rest) < 2 {
		return o, errors.New(usage)
	}

	o.lock, o.deflt = rest[0], rest[1]
	rest = rest[2:]

	for len(rest) > 0 && rest[0] != "--" {
		o.hosts = append(o.hosts, rest[0])
		rest = rest[1:]
	}

	if len(rest) > 0 {
		o.command = rest[1:]
	}

	if len(o.hosts) == 0 || (!o.status && len(o.command) == 0) {
		return o, errors.New(usage)
	}

	if o.cwd == "" {
		o.cwd, _ = os.Getwd()
	}

	if err := validRemoteDir(o.remoteDir); err != nil {
		return o, err
	}

	return o, ValidNeed(o.need, o.hosts)
}

func validRemoteDir(dir string) error {
	if dir == "" {
		return nil
	}

	if dir == "." || strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, "~") || strings.Contains(dir, "..") ||
		strings.ContainsAny(dir, " \t\r\n'\"\\$;|&<>()`") {
		return fmt.Errorf("--remote-dir %q: want a clean relative path without '..' or shell metacharacters", dir)
	}

	return nil
}

func run(args []string, out io.Writer) int {
	o, err := parse(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "vmslot:", err)

		return 2
	}

	q := &queue{
		sp:  Spool{Dir: o.lock + ".queue", Lock: o.lock, Default: o.deflt},
		rem: newRemote(), tm: defaultTimings(), o: o, out: out,
	}

	if o.status {
		printStatus(out, q.sp, o.hosts, time.Now())

		return 0
	}

	return q.run()
}

// queue is one job's view of the queue.
type queue struct {
	sp  Spool
	rem Remote
	tm  timings
	o   options
	out io.Writer
	t   Ticket
	mu  sync.Mutex // out, from the watchdog
}

func (q *queue) say(format string, args ...any) {
	q.mu.Lock()
	defer q.mu.Unlock()

	fmt.Fprintf(q.out, "vmslot: "+format+"\n", args...)
}

// event logs an automatic action in the job's output and the event log.
func (q *queue) event(host, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	q.say("%s: %s", host, msg)
	q.sp.Event(time.Now(), host, msg+" (job: "+q.o.cwd+")")
}

func (q *queue) run() int {
	o := q.o
	now := time.Now()
	q.t = Ticket{
		ID: NewID(now, os.Getpid()), PID: os.Getpid(), Queued: now, Dir: o.cwd,
		What: strings.Join(o.command, " "), Hosts: o.hosts, Need: o.need, DiskMB: o.disk, All: o.all,
	}

	if len(o.hosts) == 1 && o.need == "" && !o.all {
		q.say("pinned to %s (a single host in VM_SLOTS): it waits for %s even while other test Macs are free; VM_NEED=mini|macos26 states a real need",
			o.hosts[0], o.hosts[0])
	}

	if err := q.sp.Enqueue(q.t); err != nil {
		fmt.Fprintln(os.Stderr, "vmslot:", err)

		return 1
	}

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)

	w := waiting{since: now, lastLog: now, said: map[string]bool{}}

	for {
		select {
		case sig := <-sigs:
			q.sp.Dequeue(q.t.ID)

			return 128 + signum(sig)
		default:
		}

		host, f, err := q.attempt(&w)

		switch {
		case err != nil:
			q.sp.Dequeue(q.t.ID)
			fmt.Fprintln(os.Stderr, "vmslot:", err)

			return 1
		case host == allSlots:
			return q.runAll(sigs)
		case f != nil:
			q.sp.Dequeue(q.t.ID)

			if w.announced {
				q.say("starting on %s after %s in the queue", host, time.Since(now).Round(time.Second))
			}

			return q.runOn(host, f, sigs)
		}

		timer := time.NewTimer(q.tm.poll)
		select {
		case sig := <-sigs:
			timer.Stop()
			q.sp.Dequeue(q.t.ID)

			return 128 + signum(sig)
		case <-timer.C:
		}
	}
}

// allSlots is what attempt returns when an --all job may start.
const allSlots = "\x00all"

func signum(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return int(s)
	}

	return 0
}

// waiting is what a waiting job has told its output so far.
type waiting struct {
	since, lastLog    time.Time
	announced, warned bool
	said              map[string]bool // "host: why" refusals already printed
}

// attempt makes one scheduling round: it returns the slot the job took,
// with its lock file, or allSlots, or nothing while the job waits.
func (q *queue) attempt(w *waiting) (string, *os.File, error) {
	slots := q.slots(q.o.hosts)

	unlock, err := q.sp.Mutex()
	if err != nil {
		return "", nil, err
	}

	tickets := q.sp.Queue()

	for _, other := range tickets {
		for _, h := range other.Hosts {
			if _, ok := slots[h]; !ok {
				slots[h] = q.slot(h)
			}
		}
	}

	host, ok := Pick(tickets, slots, q.t.ID)

	if ok && q.t.All {
		unlock()

		return allSlots, nil, nil
	}

	if !ok {
		unlock()
	} else {
		f, use, err := q.take(host, w, unlock)
		if err != nil || use {
			return host, f, err
		}
	}

	q.tell(w, tickets, slots)

	return "", nil, nil
}

// take locks host for the job, after the queue mutex (unlock) is
// released, and checks the slot: it returns the lock file when the job
// may use the slot.
func (q *queue) take(host string, w *waiting, unlock func()) (*os.File, bool, error) {
	f, got, err := q.sp.TryLock(host)
	unlock()

	if err != nil || !got {
		return nil, false, err
	}

	why, use, err := q.ready(host)
	if err != nil {
		_ = f.Close()

		return nil, false, err
	}

	if use {
		return f, true, nil
	}

	_ = f.Close()

	if !w.said[host+why] {
		w.said[host+why] = true
		q.say("not using %s: %s", host, why)
	}

	return nil, false, nil
}

// tell prints, once, the job's place and why no slot fits it, and then
// a reminder every log interval.
func (q *queue) tell(w *waiting, tickets []Ticket, slots map[string]Slot) {
	where := func() string {
		return fmt.Sprintf("position %d of %d in the queue; %s",
			Position(tickets, q.t.ID), len(tickets), describeSlots(q.sp, q.o.hosts, slots))
	}

	if !w.announced {
		w.announced = true

		q.say("waiting for a free test Mac: %s", where())
	}

	if why := Unfit(q.t, slots); len(why) > 0 && !w.warned {
		w.warned = true

		q.say("no slot can take this job now (%s); it waits until one can", strings.Join(why, "; "))
	}

	if time.Since(w.lastLog) >= q.tm.log {
		w.lastLog = time.Now()

		q.say("still waiting after %s: %s", time.Since(w.since).Round(time.Second), where())
	}
}

// slot reads host's lock and remembered state.
func (q *queue) slot(h string) Slot {
	st := q.sp.State(h)

	return Slot{
		Host: h, Busy: q.sp.Busy(h), Info: q.sp.Info(h),
		Down:    time.Now().Before(st.DownUntil),
		Cleaned: time.Since(st.CleanedAt) <= cleanEvery,
	}
}

// slots returns the job's slots, checking (outside the queue mutex) those
// whose facts its need depends on and that were never checked or long ago.
func (q *queue) slots(hosts []string) map[string]Slot {
	out := make(map[string]Slot, len(hosts))

	for _, h := range hosts {
		hi := q.sp.Info(h)
		needsFacts := q.t.Need != "" && q.t.Need != h

		if needsFacts && (hi == nil || time.Since(hi.At) > q.tm.infoTTL) {
			if !q.sp.Busy(h) || hi == nil {
				p := q.rem.Health(h)
				q.sp.SetInfo(h, p)
			}
		}

		out[h] = q.slot(h)
	}

	return out
}

func needsHealthProbe(hi *HostInfo, force bool, ttl time.Duration) bool {
	return force || hi == nil || hi.Err != "" || (hi.GUI && !hi.WSChecked) || time.Since(hi.At) > ttl
}

// ready checks host, whose lock the job holds, and repairs what it can:
// it returns whether the job may use the slot, and why not. It fails
// when a good probe of host contradicts its lock file (Misnamed).
func (q *queue) ready(host string) (string, bool, error) {
	defaultMini := host == q.sp.Default
	force := false

	for {
		hi := q.sp.Info(host)
		// The cached probe first: a new one that fails would replace it.
		if hi != nil {
			if err := Misnamed(host, q.sp.Default, *hi); err != nil {
				return "", false, err
			}
		}

		if needsHealthProbe(hi, force, q.tm.healthTTL) {
			p := q.rem.Health(host)
			q.sp.SetInfo(host, p)
			hi = &p
		}

		if err := Misnamed(host, q.sp.Default, *hi); err != nil {
			return "", false, err
		}

		force = true
		mini := defaultMini || (hi.Err == "" && !hi.VM)
		st := q.sp.State(host)
		d := Decide(q.t, *hi, st, mini, time.Now())

		why, use, done, keepFresh := q.applyDecision(host, d, st, mini)
		if done {
			return why, use, nil
		}

		if keepFresh {
			force = false
		}
	}
}

func (q *queue) applyDecision(host string, d Decision, st SlotState, mini bool) (why string, use, done, keepFresh bool) {
	switch d.Action {
	case Use:
		if d.Why != "" {
			q.event(host, "%s", d.Why)
		}

		if st.Restarts > 0 {
			st.Restarts = 0
			q.sp.SetState(host, st)
		}

		return "", true, true, false
	case Skip:
		return d.Why, false, true, false
	case MarkDown:
		st.DownUntil, st.Reason, st.Restarts = time.Now().Add(downFor), d.Why, 0
		q.sp.SetState(host, st)
		q.event(host, "marked down for %s: %s", downFor, d.Why)

		return d.Why, false, true, false
	case Clean:
		if mini {
			return d.Why, false, true, false
		}

		q.cleanSlot(host, d.Why, st)

		return "", false, false, false
	case Restart:
		if mini {
			return d.Why, false, true, false
		}

		q.event(host, "restarting the guest: it %s (restart %d of %d)", d.Why, st.Restarts+1, maxRestarts)
		ok := q.restart(host)
		st.Restarts++
		q.sp.SetState(host, st)

		return "", false, false, ok
	}

	return "", false, true, false
}

func (q *queue) cleanSlot(host, why string, st SlotState) {
	q.event(host, "removing stale ~/bqui-dev-* copies: %s", why)

	rep, err := q.rem.Clean(host)
	if err != nil {
		rep += " (" + err.Error() + ")"
	}

	st.CleanedAt = time.Now()
	q.sp.SetState(host, st)
	q.event(host, "clean-up: %s", rep)
}

// restart restarts guest host and waits for ssh and its desktop.
func (q *queue) restart(host string) bool {
	start := time.Now()

	if err := q.rem.Restart(q.sp.Default, host); err != nil {
		q.event(host, "restart failed: %v", err)

		return false
	}

	for time.Since(start) < q.tm.restartWait {
		time.Sleep(q.tm.restartPoll)

		hi := q.rem.Health(host)
		q.sp.SetInfo(host, hi)

		if hi.Err == "" && hi.GUI && hi.WSChecked && hi.WS && hi.Leftover == "" {
			q.event(host, "restarted; ssh and desktop up after %s", time.Since(start).Round(time.Second))

			return true
		}
	}

	q.event(host, "restarted, but ssh and desktop not up after %s", q.tm.restartWait)

	return false
}

func describeSlots(sp Spool, hosts []string, slots map[string]Slot) string {
	parts := make([]string, 0, len(hosts))

	for _, h := range hosts {
		s := slots[h]

		switch {
		case s.Down:
			parts = append(parts, h+" marked down ("+sp.State(h).Reason+")")
		case !s.Busy:
			parts = append(parts, h+" free")
		default:
			if hd, ok := sp.HolderOf(h); ok {
				parts = append(parts, fmt.Sprintf("%s held by %s (%s, %s)", h, hd.What, hd.Dir, time.Since(hd.Since).Round(time.Second)))
			} else {
				parts = append(parts, h+" held by a run that does not record itself")
			}
		}
	}

	return strings.Join(parts, "; ")
}

// runAll takes the Mini's lock and every slot's, each lock file once in
// lockOrder, waiting for each while listening for signals, then runs the
// command unchanged while it holds them all.
func (q *queue) runAll(sigs chan os.Signal) int {
	var files []*os.File
	closeFiles := func() {
		for _, f := range files {
			_ = f.Close()
		}
	}

	for _, h := range q.sp.lockOrder(q.o.hosts) {
		f, sigCode, err := q.lockHost(h, sigs)
		if sigCode != 0 {
			closeFiles()
			q.sp.Dequeue(q.t.ID)

			return sigCode
		}

		if err != nil {
			closeFiles()
			q.sp.Dequeue(q.t.ID)
			fmt.Fprintln(os.Stderr, "vmslot:", err)

			return 1
		}

		files = append(files, f)
		q.sp.SetHolder(h, Holder{PID: os.Getpid(), Since: time.Now(), Dir: q.o.cwd, What: q.t.What + " (every slot)"})
	}

	q.sp.Dequeue(q.t.ID)

	return q.start(q.o.command, "", files, sigs)
}

func (q *queue) lockHost(h string, sigs chan os.Signal) (*os.File, int, error) {
	said := false

	for {
		select {
		case sig := <-sigs:
			return nil, 128 + signum(sig), nil
		default:
		}

		f, ok, err := q.sp.TryLock(h)
		if err != nil {
			return nil, 0, err
		}

		if ok {
			return f, 0, nil
		}

		if !said {
			said = true

			q.say("waiting for test Mac %s; %s", h, describeSlots(q.sp, []string{h}, map[string]Slot{h: {Host: h, Busy: true}}))
		}

		timer := time.NewTimer(q.tm.poll)
		select {
		case sig := <-sigs:
			timer.Stop()

			return nil, 128 + signum(sig), nil
		case <-timer.C:
		}
	}
}

func (q *queue) runOn(host string, f *os.File, sigs chan os.Signal) int {
	q.sp.SetHolder(host, Holder{PID: os.Getpid(), Since: time.Now(), Dir: q.o.cwd, What: q.t.What})

	q.mu.Lock()
	fmt.Fprintf(q.out, "== test Mac: %s\n", host)
	q.mu.Unlock()

	argv := slices.Concat(q.o.command, []string{"VM_HOST=" + host})

	return q.start(argv, host, []*os.File{f}, sigs)
}

// activityWriter passes output on and notes when it last came.
type activityWriter struct {
	q    *queue
	last *time.Time
}

func (w activityWriter) Write(p []byte) (int, error) {
	w.q.mu.Lock()
	defer w.q.mu.Unlock()

	*w.last = time.Now()

	return w.q.out.Write(p)
}

// start runs argv in its own process group while this process holds the
// lock files, forwards signals, ends the group when it runs too long or
// goes quiet, and returns the command's exit status once the whole group
// has exited. The files are not passed on (Go opens them close-on-exec):
// a child inheriting one would hold the slot after the job, unrecorded,
// as long as that child lived (an ssh connection master, a stray app).
//
// The locks therefore end with this process. On Linux, where the queue
// runs, the job's process gets SIGTERM when this process dies, even by
// SIGKILL (jobProcAttr), so a killed queue does not leave its job running
// on a slot another job may take. Only that process gets the signal: make
// passes it on to its recipes, but a grandchild that ignores SIGTERM, or
// one in its own session, can still run on after the lock is gone.
func (q *queue) start(argv []string, host string, files []*os.File, sigs chan os.Signal) int {
	last := time.Now()
	w := activityWriter{q, &last}

	// The parent-death signal follows the thread that starts the job: keep
	// it until the job ends.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	//nolint:gosec // G204: the job's own command, from its caller's command line.
	cmd := exec.CommandContext(context.Background(), argv[0], argv[1:]...)
	cmd.Dir = q.o.cwd
	cmd.Stdout, cmd.Stderr = w, w
	cmd.SysProcAttr = jobProcAttr()

	if err := cmd.Start(); err != nil {
		for _, f := range files {
			_ = f.Close()
		}

		fmt.Fprintln(os.Stderr, "vmslot:", err)

		return 127
	}

	done := make(chan struct{})
	stuck := make(chan string, 1)
	killed := make(chan struct{})

	go q.watch(cmd.Process.Pid, &last, sigs, done, killed, stuck)

	err := cmd.Wait()
	q.waitGroup(cmd.Process.Pid, host, killed)
	close(done)

	select {
	case why := <-stuck:
		q.endStuck(host, why)
	default:
	}

	for _, f := range files {
		_ = f.Close()
	}

	return exitCode(err)
}

// waitGroup returns once process group pgid has no process left, so the
// slot's lock outlives every process the job left behind in its group;
// watch still forwards signals and ends the group when it runs too long
// or goes quiet. Processes that start their own session (ssh -f, a
// daemon) leave the group and hold no lock.
//
// Once watch has sent SIGKILL (killed closes), it waits killGrace more at
// most: a process that outlives SIGKILL (a zombie nobody reaps, one stuck
// in an uninterruptible wait) would keep the slot forever. It then frees
// the slot and names what remains.
func (q *queue) waitGroup(pgid int, host string, killed <-chan struct{}) {
	what := host
	if what == "" {
		what = "the test Macs"
	}

	said := false

	var deadline time.Time

	for groupAlive(pgid) {
		if !said {
			said = true

			q.say("the job ended; waiting for the processes it left in its group before freeing %s", what)
		}

		select {
		case <-killed:
			if deadline.IsZero() {
				deadline = time.Now().Add(q.tm.killGrace)
			}
		default:
		}

		if !deadline.IsZero() && time.Now().After(deadline) {
			q.say("freeing %s with processes of the job's group left after SIGKILL: %s", what, groupProcs(pgid))

			return
		}

		time.Sleep(q.tm.poll)
	}
}

// groupAlive reports whether process group pgid has a process left; a
// variable so tests can stand in a group that outlives SIGKILL.
var groupAlive = func(pgid int) bool { return syscall.Kill(-pgid, 0) == nil }

// groupProcs lists the processes of group pgid as "pid stat command"
// entries, at most 10, for the log.
func groupProcs(pgid int) string {
	out, err := exec.CommandContext(context.Background(), "ps", "-eo", "pid=,pgid=,stat=,args=").Output()
	if err != nil {
		return "(ps failed: " + err.Error() + ")"
	}

	var procs []string

	for line := range strings.SplitSeq(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[1] != strconv.Itoa(pgid) {
			continue
		}

		if len(procs) == 10 {
			procs = append(procs, "…")

			break
		}

		procs = append(procs, f[0]+" "+f[2]+" "+strings.Join(f[3:], " "))
	}

	if len(procs) == 0 {
		return "(none listed)"
	}

	return strings.Join(procs, "; ")
}

// watch forwards signals to the job's process group and ends the group
// when the job runs past its timeout or goes quiet, saying why on stuck
// and closing killed if it had to send SIGKILL.
func (q *queue) watch(pgid int, last *time.Time, sigs chan os.Signal, done, killed chan struct{}, stuck chan string) {
	began := time.Now()
	tick := time.NewTicker(q.tm.poll)

	defer tick.Stop()

	for {
		select {
		case sig := <-sigs:
			_ = syscall.Kill(-pgid, syscall.Signal(signum(sig)))
		case <-done:
			return
		case <-tick.C:
			why := q.stuckWhy(began, last)
			if why == "" {
				continue
			}

			stuck <- why

			_ = syscall.Kill(-pgid, syscall.SIGTERM)

			select {
			case <-done:
			case <-time.After(q.tm.killGrace):
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
				close(killed)
			}

			return
		}
	}
}

// stuckWhy says why a job that began at began and last wrote at last is
// stuck, or "" while it is not.
func (q *queue) stuckWhy(began time.Time, last *time.Time) string {
	q.mu.Lock()
	quiet := time.Since(*last)
	q.mu.Unlock()

	switch {
	case q.o.timeout > 0 && time.Since(began) > q.o.timeout:
		return fmt.Sprintf("ran past its timeout of %s", q.o.timeout)
	case q.o.idle > 0 && quiet > q.o.idle:
		return fmt.Sprintf("printed nothing for %s", q.o.idle)
	}

	return ""
}

// exitCode is a finished command's exit status, 128+N for signal N.
func exitCode(err error) int {
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}

		return ee.ExitCode()
	}

	if err != nil {
		return 1
	}

	return 0
}

// endStuck reports a stuck job, ends its processes on its slot (while the
// job still holds the slot's lock) and has the slot checked before reuse.
func (q *queue) endStuck(host, why string) {
	hosts := q.o.hosts
	if host != "" {
		hosts = []string{host}
	}

	for _, h := range hosts {
		msg := "ended a stuck job: it " + why + "; its local processes ended"

		switch {
		case q.o.remoteDir == "":
		case q.o.remoteDir == userDir && h == q.sp.Default:
			msg += "; processes of ~/" + userDir + " on the Mini left running: that folder holds the user's own builds"
		default:
			rep, err := q.rem.Kill(h, q.o.remoteDir)
			if err != nil {
				rep += " (" + err.Error() + ")"
			}

			msg += "; on the slot, processes of ~/" + q.o.remoteDir + ": " + rep
		}

		q.event(h, "%s", msg)
		q.sp.ForgetInfo(h)
	}
}
