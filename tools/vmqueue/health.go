package main

import (
	"fmt"
	"time"
)

// SlotState is what the queue remembers about a slot between jobs.
type SlotState struct {
	Restarts  int       `json:"restarts"`  // failed restarts in a row
	DownUntil time.Time `json:"downUntil"` // skipped until then
	Reason    string    `json:"reason,omitempty"`
	CleanedAt time.Time `json:"cleanedAt"` // last removal of stale copies
}

// Action is what the job holding a slot's lock does before using it.
type Action int

const (
	Use      Action = iota // healthy: run the job
	Skip                   // not for this job now: release and wait
	Clean                  // guest low on disk: remove stale copies, check again
	Restart                // guest broken: restart it, check again
	MarkDown               // broken and not repairable now: skip it for downFor
)

func (a Action) String() string {
	return [...]string{"use", "skip", "clean", "restart", "mark down"}[a]
}

// Decision is an Action and why.
type Decision struct {
	Action Action
	Why    string
}

// Limits of the repairs.
const (
	maxRestarts = 2                // failed restarts in a row before a guest is marked down
	downFor     = 30 * time.Minute // how long a down slot is skipped
	cleanEvery  = 10 * time.Minute // a guest is cleaned at most this often
)

// Misnamed reports a slot whose good probe contradicts its lock file.
// The default host's lock is the plain lock file, which every job takes
// for the Mini: a default host that is a guest (vm=1) gets the Mini's
// lock, and another host that is bare metal (vm=0) is the Mini under a
// second name with a second lock file; either way two jobs can share a
// test Mac. A failed probe proves nothing and passes.
func Misnamed(host, deflt string, hi HostInfo) error {
	switch {
	case hi.Err != "":
		return nil
	case host == deflt && hi.VM:
		return fmt.Errorf("DEFAULT_HOST %s is a macOS guest (its probe found vm=1), but it takes the Mini's lock file: "+
			"pass the Mini itself as DEFAULT_HOST (make: VM_MINI)", host)
	case host != deflt && !hi.VM:
		return fmt.Errorf("%s is a bare-metal Mac (its probe found vm=0) but not DEFAULT_HOST %s: if it is the Mini "+
			"under another name, its own lock file would let two jobs onto the Mini; name the Mini %s in VM_SLOTS, or set VM_MINI=%s",
			host, deflt, deflt, host)
	}

	return nil
}

// Decide chooses what the job that holds slot host's lock does, from the
// slot's health hi and remembered state st. mini is true for the Mini
// itself: the user's machine, never restarted and never cleaned, only
// marked down with a message.
func Decide(t Ticket, hi HostInfo, st SlotState, mini bool, now time.Time) Decision {
	if hi.Err == "" && !hi.VM {
		mini = true
	}

	if now.Before(st.DownUntil) {
		return Decision{Skip, fmt.Sprintf("marked down until %s: %s", st.DownUntil.Format("15:04"), st.Reason)}
	}

	var broken string

	switch {
	case hi.Err != "":
		broken = "does not answer ssh (" + hi.Err + ")"
	case !hi.GUI:
		broken = "has no desktop session (Finder and Dock are not running)"
	case hi.GUI && hi.WSChecked && !hi.WS:
		broken = "WindowServer did not answer within 20s"
	case hi.Leftover != "" && !mini:
		broken = "runs leftover processes of a dead job: " + hi.Leftover
	}

	if broken != "" {
		switch {
		case mini:
			return Decision{MarkDown, broken + "; the Mini is the user's machine and is never restarted: check it by hand"}
		case st.Restarts >= maxRestarts:
			return Decision{MarkDown, fmt.Sprintf("%s after %d failed restarts", broken, st.Restarts)}
		default:
			return Decision{Restart, broken}
		}
	}

	if t.DiskMB > 0 && hi.FreeMB < t.DiskMB {
		low := fmt.Sprintf("%d MB free, the job needs %d MB", hi.FreeMB, t.DiskMB)
		if !mini && now.Sub(st.CleanedAt) > cleanEvery {
			return Decision{Clean, low}
		}

		return Decision{Skip, low}
	}

	if hi.Leftover != "" {
		return Decision{Use, "leftover processes left running (not started by this job): " + hi.Leftover}
	}

	return Decision{Use, ""}
}
