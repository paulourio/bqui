package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Spool is the queue's folder: one ticket file per waiting job, the
// probe cache per host, and the mutex that orders scheduling decisions.
// The per-host lock files stay the exclusion between jobs, so runs from
// checkouts whose vmslot.sh predates the queue still never share a slot.
type Spool struct {
	Dir     string // <lock>.queue
	Lock    string // the default host's lock file
	Default string // the host whose lock file is Lock
}

// Lockfile is host's lock file: Lock for the default host, Lock.<host>
// for the others, as tools/vmslot.sh has always named them.
func (sp Spool) Lockfile(host string) string {
	if host == sp.Default {
		return sp.Lock
	}

	return sp.Lock + "." + sanitize(host)
}

// lockOrder is the hosts whose locks a job that holds every slot
// (--all) takes, in the order it takes them:
//   - the default host first, also when hosts leaves it out: such a job
//     loads the whole Mini, on which the guests run;
//   - then the others ordered by lock file, so that two such jobs whose
//     host lists differ in order never wait on each other;
//   - each lock file once, since flock(2) locks of one process conflict
//     across opens, and a repeated host or two names that sanitize alike
//     would make the job wait forever on its own lock.
func (sp Spool) lockOrder(hosts []string) []string {
	byFile := map[string]string{sp.Lock: sp.Default}

	for _, h := range hosts {
		if p := sp.Lockfile(h); byFile[p] == "" {
			byFile[p] = h
		}
	}

	files := make([]string, 0, len(byFile))

	for p := range byFile {
		if p != sp.Lock {
			files = append(files, p)
		}
	}

	slices.Sort(files)

	out := []string{sp.Default}
	for _, p := range files {
		out = append(out, byFile[p])
	}

	return out
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}

		return '_'
	}, s)
}

const (
	ticketExt = ".ticket"
	// The spool sits under .git and only the user's own jobs read it.
	filePerm = 0o600
	dirPerm  = 0o700
)

// Enqueue writes t's ticket.
func (sp Spool) Enqueue(t Ticket) error {
	if err := os.MkdirAll(sp.Dir, dirPerm); err != nil {
		return err
	}

	return writeJSON(filepath.Join(sp.Dir, t.ID+ticketExt), t)
}

// Dequeue removes ticket id.
func (sp Spool) Dequeue(id string) {
	_ = os.Remove(filepath.Join(sp.Dir, id+ticketExt))
}

// Queue reads the tickets oldest first, dropping (and deleting) those
// whose job is gone.
func (sp Spool) Queue() []Ticket {
	entries, err := os.ReadDir(sp.Dir)
	if err != nil {
		return nil
	}

	var out []Ticket

	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ticketExt) {
			continue
		}

		var t Ticket

		p := filepath.Join(sp.Dir, e.Name())
		if err := readJSON(p, &t); err != nil {
			// A ticket being written reads as empty; one older than a
			// minute that still fails is junk.
			if fi, serr := os.Stat(p); serr == nil && time.Since(fi.ModTime()) > time.Minute {
				_ = os.Remove(p)
			}

			continue
		}

		if !alive(t.PID) {
			_ = os.Remove(p)

			continue
		}

		out = append(out, t)
	}

	slices.SortFunc(out, func(a, b Ticket) int { return strings.Compare(a.ID, b.ID) })

	return out
}

// NewID is a ticket ID that sorts by enqueue time.
func NewID(now time.Time, pid int) string {
	return fmt.Sprintf("%020d-%08d", now.UnixNano(), pid)
}

func alive(pid int) bool {
	if pid <= 0 {
		return false
	}

	err := syscall.Kill(pid, 0)

	return err == nil || errors.Is(err, syscall.EPERM)
}

// Info reads host's cached probe, nil when there is none.
func (sp Spool) Info(host string) *HostInfo {
	var hi HostInfo
	if err := readJSON(filepath.Join(sp.Dir, "host-"+sanitize(host)+".json"), &hi); err != nil {
		return nil
	}

	return &hi
}

// SetInfo caches host's probe for every job.
func (sp Spool) SetInfo(host string, hi HostInfo) {
	_ = os.MkdirAll(sp.Dir, dirPerm)
	_ = writeJSON(filepath.Join(sp.Dir, "host-"+sanitize(host)+".json"), hi)
}

// Holder is who holds a slot's lock, as its holder recorded.
type Holder struct {
	PID   int       `json:"pid"`
	Since time.Time `json:"since"`
	Dir   string    `json:"dir"`
	What  string    `json:"what"`
}

// SetHolder records h as the holder of host's lock. The file also keeps
// the first line of the plain-text format (pid) that tools reading it
// with read -r expect.
func (sp Spool) SetHolder(host string, h Holder) {
	b, _ := json.Marshal(h)
	_ = os.WriteFile(sp.Lockfile(host)+".holder", []byte(strconv.Itoa(h.PID)+"\n"+string(b)+"\n"), filePerm)
}

// HolderOf reads host's holder; ok is false when the record is missing
// or its job is gone (the lock is free or held by a run that does not
// record itself).
func (sp Spool) HolderOf(host string) (Holder, bool) {
	b, err := os.ReadFile(sp.Lockfile(host) + ".holder")
	if err != nil {
		return Holder{}, false
	}

	_, rest, _ := strings.Cut(string(b), "\n")

	var h Holder
	if json.Unmarshal([]byte(strings.TrimSpace(rest)), &h) != nil || !alive(h.PID) {
		return Holder{}, false
	}

	return h, true
}

// TryLock takes host's lock without waiting; the file stays open (and
// the lock held) until it is closed, also in child processes it is
// passed to.
func (sp Spool) TryLock(host string) (*os.File, bool, error) {
	return tryLock(sp.Lockfile(host))
}

// LockWait takes host's lock, waiting for it.
func (sp Spool) LockWait(host string) (*os.File, error) {
	f, err := os.OpenFile(sp.Lockfile(host), os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePerm)
	if err != nil {
		return nil, err
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()

		return nil, err
	}

	return f, nil
}

// Busy reports whether host's lock is held, by testing it.
func (sp Spool) Busy(host string) bool {
	f, ok, err := sp.TryLock(host)
	if err != nil {
		return true
	}

	if ok {
		_ = f.Close()
	}

	return !ok
}

// Mutex serializes scheduling decisions across jobs.
func (sp Spool) Mutex() (func(), error) {
	if err := os.MkdirAll(sp.Dir, dirPerm); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(filepath.Join(sp.Dir, ".mutex"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePerm)
	if err != nil {
		return nil, err
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()

		return nil, err
	}

	return func() { _ = f.Close() }, nil
}

func tryLock(path string) (*os.File, bool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePerm)
	if err != nil {
		return nil, false, err
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()

		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}

		return nil, false, err
	}

	return f, true, nil
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}

	tmp := path + ".tmp" + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, b, filePerm); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	if len(b) == 0 {
		return fs.ErrNotExist
	}

	return json.Unmarshal(b, v)
}
