package main

import (
	"fmt"
	"io"
	"strings"
	"time"
)

// statusEvents is how many automatic actions --status shows.
const statusEvents = 10

// printStatus writes what runs on each slot, the queue in order and the
// last automatic actions.
func printStatus(w io.Writer, sp Spool, hosts []string, now time.Time) {
	fmt.Fprintln(w, "test Macs:")

	for _, h := range hosts {
		fmt.Fprintf(w, "  %-20s %s\n", h, slotLine(sp, h, now))
	}

	queue := sp.Queue()
	if len(queue) == 0 {
		fmt.Fprintln(w, "queue: empty")
	} else {
		fmt.Fprintf(w, "queue (%d, oldest first):\n", len(queue))

		for i, t := range queue {
			fmt.Fprintf(w, "  %d. waiting %s: %s (%s; %s)\n", i+1, now.Sub(t.Queued).Round(time.Second), t.What, t.Dir, needText(t))
		}
	}

	if ev := sp.Events(statusEvents); len(ev) > 0 {
		fmt.Fprintln(w, "last automatic actions:")

		for _, e := range ev {
			fmt.Fprintln(w, "  "+e)
		}
	}
}

// slotLine says what runs on host, whether it is marked down and what
// its last health check found.
func slotLine(sp Spool, h string, now time.Time) string {
	line := "free"

	if sp.Busy(h) {
		line = "busy: a run that does not record itself"
		if hd, ok := sp.HolderOf(h); ok {
			line = fmt.Sprintf("running for %s: %s (%s)", now.Sub(hd.Since).Round(time.Second), hd.What, hd.Dir)
		}
	}

	if st := sp.State(h); now.Before(st.DownUntil) {
		line += fmt.Sprintf("; MARKED DOWN until %s: %s", st.DownUntil.Format("15:04"), st.Reason)
	}

	hi := sp.Info(h)

	switch {
	case hi == nil:
	case hi.Err != "":
		line += fmt.Sprintf(" [no answer at %s]", hi.At.Format("15:04"))
	default:
		desk := "desktop up"

		switch {
		case !hi.GUI:
			desk = "NO DESKTOP"
		case hi.WSChecked && !hi.WS:
			desk = "WINDOWSERVER WEDGED"
		}

		line += fmt.Sprintf(" [macOS %s, %d MB free, %s at %s]", hi.OS, hi.FreeMB, desk, hi.At.Format("15:04"))
	}

	return line
}

func needText(t Ticket) string {
	switch {
	case t.All:
		return "every slot of " + strings.Join(t.Hosts, " ")
	case t.Need != "":
		return "needs " + t.Need
	default:
		return "any of " + strings.Join(t.Hosts, " ")
	}
}
