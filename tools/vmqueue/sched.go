package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Ticket is one job waiting in the queue. Tickets run oldest first: a job
// starts when it is the oldest ticket that some free slot fits.
type Ticket struct {
	ID     string    `json:"id"` // sortable: enqueue time in ns, then pid
	PID    int       `json:"pid"`
	Queued time.Time `json:"queued"`
	Dir    string    `json:"dir"`    // the folder the job runs in
	What   string    `json:"what"`   // the job's command
	Hosts  []string  `json:"hosts"`  // the slots it may use, in preference order
	Need   string    `json:"need"`   // "", "mini", "macos<N>" or a host
	DiskMB int       `json:"diskMB"` // free space it needs in the slot's home
	All    bool      `json:"all"`    // holds every slot in Hosts at once
}

// HostInfo is what a health check of a slot found.
type HostInfo struct {
	OS        string    `json:"os"` // macOS product version, e.g. "26.1"
	VM        bool      `json:"vm"` // a guest, not the Mini itself
	FreeMB    int       `json:"freeMB"`
	GUI       bool      `json:"gui"`                 // Finder and Dock run for the login user
	WS        bool      `json:"ws"`                  // WindowServer answered within 20s
	WSChecked bool      `json:"wsChecked,omitempty"` // true when healthScript probed ws= (absent in older worktrees)
	Leftover  string    `json:"leftover,omitempty"`  // bqui or test processes nobody's job owns
	At        time.Time `json:"at"`
	Err       string    `json:"err,omitempty"` // ssh failed
}

// Slot is one test Mac as the scheduler sees it.
type Slot struct {
	Host string
	Busy bool
	Down bool // marked down for a while (SlotState)
	// Cleaned: stale copies were removed lately, so low disk stays low.
	Cleaned bool
	Info    *HostInfo // nil: never checked
}

// Needs the scheduler knows besides a host name.
const (
	NeedMini  = "mini"  // the Mini itself (Apple Intelligence, Writing Tools)
	needMacOS = "macos" // macos<N>: a slot running macOS N
)

// ValidNeed reports whether need is a requirement the scheduler reads.
func ValidNeed(need string, hosts []string) error {
	switch {
	case need == "", need == NeedMini, slices.Contains(hosts, need):
		return nil
	case strings.HasPrefix(need, needMacOS):
		if _, err := strconv.Atoi(strings.TrimPrefix(need, needMacOS)); err == nil {
			return nil
		}
	}

	return fmt.Errorf("VM_NEED=%q: want %q, macos<N> (e.g. macos26) or one of the slots %s",
		need, NeedMini, strings.Join(hosts, " "))
}

// fits reports whether slot s can take ticket t, and why not. A slot
// never checked fits any need that does not depend on what a check finds;
// a broken slot still fits, since taking it repairs it (Decide).
func fits(t Ticket, s Slot) (bool, string) {
	if !slices.Contains(t.Hosts, s.Host) {
		return false, "not in the job's slots"
	}

	if s.Down {
		return false, "marked down"
	}

	info := s.Info

	switch {
	case t.Need == "" || t.Need == s.Host:
	case t.Need == NeedMini:
		if info == nil || info.Err != "" || info.VM {
			return false, "not the Mini"
		}
	case strings.HasPrefix(t.Need, needMacOS):
		want := strings.TrimPrefix(t.Need, needMacOS)
		if info == nil || info.Err != "" || strings.SplitN(info.OS, ".", 2)[0] != want {
			return false, "not macOS " + want
		}
	default:
		return false, "not " + t.Need
	}

	if info != nil && info.Err == "" && t.DiskMB > 0 && info.FreeMB < t.DiskMB && (!info.VM || s.Cleaned) {
		// A guest gets a clean-up of stale copies first (Decide); the
		// Mini is left alone.
		return false, fmt.Sprintf("%d MB free, the job needs %d MB", info.FreeMB, t.DiskMB)
	}

	return true, ""
}

// awaitsCheck reports whether free slot s is one t's need depends on and
// that was never checked: whether it fits t is not known yet.
func awaitsCheck(t Ticket, s Slot) bool {
	return s.Info == nil && !s.Down && (t.Need == NeedMini || strings.HasPrefix(t.Need, needMacOS))
}

// Pick returns the slot ticket me may take now: walking the queue oldest
// first, each ticket claims the first free slot of its Hosts that fits
// it, so me gets a slot only after every older ticket that can run has
// one. Free slots never checked, which a ticket's need depends on, are
// held for that ticket until their first checks land (the ticket probes
// them outside the queue mutex), so a younger ticket cannot take the one
// it needs meanwhile.
// An --all ticket claims every slot, free or busy, so younger tickets
// wait behind it; it starts (taking its locks in order) once it is the
// oldest.
func Pick(queue []Ticket, slots map[string]Slot, me string) (host string, ok bool) {
	free := make(map[string]bool, len(slots))
	for h, s := range slots {
		free[h] = !s.Busy
	}

	for i, t := range queue {
		if t.All {
			return "", t.ID == me && i == 0
		}

		if h := claim(t, slots, free); t.ID == me {
			return h, h != ""
		}
	}

	return "", false
}

// claim takes from free the slot ticket t gets in Pick's walk: the first
// free slot of its Hosts that fits it, returned. Without one, it holds
// every free slot awaiting t's checks ("" returned): any of them may turn
// out to be the one t needs, and each hold ends when its check lands.
func claim(t Ticket, slots map[string]Slot, free map[string]bool) string {
	var pending []string

	for _, h := range t.Hosts {
		s, known := slots[h]
		if !known || !free[h] {
			continue
		}

		if ok, _ := fits(t, s); ok {
			free[h] = false

			return h
		}

		if awaitsCheck(t, s) {
			pending = append(pending, h)
		}
	}

	for _, h := range pending {
		free[h] = false
	}

	return ""
}

// Position is me's 1-based place in the queue, 0 when it is not queued.
func Position(queue []Ticket, me string) int {
	for i, t := range queue {
		if t.ID == me {
			return i + 1
		}
	}

	return 0
}

// Unfit lists, for a ticket that no slot can take even when free, why
// each of its slots refuses it; empty when some slot fits.
func Unfit(t Ticket, slots map[string]Slot) []string {
	var out []string

	for _, h := range t.Hosts {
		s, known := slots[h]
		if !known {
			continue
		}

		ok, why := fits(t, s)
		if ok {
			return nil
		}

		out = append(out, h+": "+why)
	}

	return out
}
