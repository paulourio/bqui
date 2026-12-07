package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// State reads host's remembered state.
func (sp Spool) State(host string) SlotState {
	var st SlotState

	_ = readJSON(filepath.Join(sp.Dir, "state-"+sanitize(host)+".json"), &st)

	return st
}

// SetState saves host's state.
func (sp Spool) SetState(host string, st SlotState) {
	_ = os.MkdirAll(sp.Dir, dirPerm)
	_ = writeJSON(filepath.Join(sp.Dir, "state-"+sanitize(host)+".json"), st)
}

// ForgetInfo drops host's cached health, so the next job checks it.
func (sp Spool) ForgetInfo(host string) {
	_ = os.Remove(filepath.Join(sp.Dir, "host-"+sanitize(host)+".json"))
}

// The event log keeps the queue's automatic actions. It is cut back to
// its last eventsKeep lines once it passes eventsMaxBytes.
const (
	eventsFile     = "events.log"
	eventsMaxBytes = 256 << 10
	eventsKeep     = 200
)

// Event appends one automatic action to the log.
func (sp Spool) Event(now time.Time, host, msg string) {
	_ = os.MkdirAll(sp.Dir, dirPerm)
	p := filepath.Join(sp.Dir, eventsFile)

	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePerm)
	if err != nil {
		return
	}

	fmt.Fprintf(f, "%s %s: %s\n", now.Format("2006-01-02 15:04:05"), host, strings.ReplaceAll(msg, "\n", " "))
	_ = f.Close()

	if fi, err := os.Stat(p); err == nil && fi.Size() > eventsMaxBytes {
		_ = writeLines(p, sp.Events(eventsKeep))
	}
}

// Events returns the last n events, oldest first.
func (sp Spool) Events(n int) []string {
	b, err := os.ReadFile(filepath.Join(sp.Dir, eventsFile))
	if err != nil || len(b) == 0 {
		return nil
	}

	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}

	return lines
}

func writeLines(path string, lines []string) error {
	tmp := path + ".tmp" + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), filePerm); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}
