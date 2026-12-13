package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPickHoldsUncheckedSlotForOlderNeed: a slot never checked, which an
// older ticket's need depends on, is not handed to a younger ticket while
// the older one's first check is in flight. Once checked, a slot that does
// not fit the older ticket goes to the younger one.
func TestPickHoldsUncheckedSlotForOlderNeed(t *testing.T) {
	older := Ticket{ID: "1", Hosts: []string{"vm26"}, Need: "macos26"}
	younger := tk("2", "vm26")

	cold := map[string]Slot{"vm26": {Host: "vm26"}}
	if got, ok := Pick([]Ticket{older, younger}, cold, "2"); ok {
		t.Errorf("younger ticket took the unchecked slot %q ahead of the older --need ticket", got)
	}

	// Control: checked and running another macOS, the slot is free for
	// the younger ticket.
	other := map[string]Slot{"vm26": {Host: "vm26", Info: guest("27.0", 9000)}}
	if got, _ := Pick([]Ticket{older, younger}, other, "2"); got != "vm26" {
		t.Errorf("checked slot that does not fit the older ticket: younger got %q, want vm26", got)
	}

	// Checked and fitting, the older ticket takes it.
	right := map[string]Slot{"vm26": {Host: "vm26", Info: guest("26.1", 9000)}}
	if got, _ := Pick([]Ticket{older, younger}, right, "1"); got != "vm26" {
		t.Errorf("older ticket: %q, want vm26", got)
	}

	// A slot that already fits the older ticket is claimed and an
	// unchecked one is left to the younger ticket.
	mixed := map[string]Slot{"vm26": right["vm26"], "new": {Host: "new"}}
	o2 := Ticket{ID: "1", Hosts: []string{"new", "vm26"}, Need: "macos26"}

	if got, _ := Pick([]Ticket{o2, tk("2", "new")}, mixed, "2"); got != "new" {
		t.Errorf("unchecked slot with a fitting one claimed: younger got %q, want new", got)
	}

	// A ticket without a need does not hold an unchecked slot.
	if got, _ := Pick([]Ticket{tk("1", "vm1"), tk("2", "new")}, map[string]Slot{"new": {Host: "new"}}, "2"); got != "new" {
		t.Errorf("no need: younger got %q, want new", got)
	}

	// Every slot cold (a fresh spool): the older macos26 ticket holds them
	// all, since any may be the macOS 26 one, so younger tickets without a
	// need take none of them, vm26 included (review case).
	hosts := []string{"mini", "vm1", "vm26"}
	allCold := map[string]Slot{"mini": {Host: "mini"}, "vm1": {Host: "vm1"}, "vm26": {Host: "vm26"}}
	q := []Ticket{{ID: "1", Hosts: hosts, Need: "macos26"}, tk("2", hosts...), tk("3", hosts...)}

	for _, id := range []string{"2", "3"} {
		if got, ok := Pick(q, allCold, id); ok {
			t.Errorf("every slot cold: younger ticket %s took %q ahead of the older macos26 ticket", id, got)
		}
	}

	// Control: once checked, the slots that are not macOS 26 go to the
	// younger tickets and vm26 waits for the older one.
	checked := map[string]Slot{
		"mini": {Host: "mini", Info: &HostInfo{OS: "27.0", FreeMB: 9000, GUI: true, WS: true}},
		"vm1":  {Host: "vm1", Info: guest("27.0", 9000)},
		"vm26": {Host: "vm26", Info: guest("26.1", 9000)},
	}

	for id, want := range map[string]string{"1": "vm26", "2": "mini", "3": "vm1"} {
		if got, _ := Pick(q, checked, id); got != want {
			t.Errorf("checked slots: ticket %s got %q, want %q", id, got, want)
		}
	}
}

// TestQueueColdCacheKeepsFIFO: an older --need ticket whose first health
// probe of a cold slot is still running keeps its place: a younger ticket
// without a need does not take the slot meanwhile.
func TestQueueColdCacheKeepsFIFO(t *testing.T) {
	h := newHarness(t)

	// Ticket 1's probe takes 300 ms, so ticket 2 queues while it runs.
	slowRemote := `#!/bin/sh
op=$1
if [ "$op" = health ]; then
  touch "$FAKE/probe-started"
  sleep 0.3
  printf 'free=4194304\nos=26.1\nvm=1\ngui=1\nws=1\nleft=\n'
fi
exit 0
`
	remote := filepath.Join(filepath.Dir(h.fake), "slow_remote.sh")
	if err := os.WriteFile(remote, []byte(slowRemote), 0o755); err != nil {
		t.Fatal(err)
	}

	h.file("vm26.health", "free=4194304\nos=26.1\nvm=1\ngui=1\nws=1\nleft=\n")

	order := filepath.Join(h.fake, "order")
	run := func(remotePath string, args ...string) {
		c := exec.Command(h.bin, args...)
		c.Env = append(os.Environ(), "VMQUEUE_FAST=1", "VMQUEUE_REMOTE="+remotePath, "FAKE="+h.fake)

		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
	}

	var wg sync.WaitGroup

	wg.Go(func() {
		run(remote, "--need", "macos26", h.lock, "mini", "vm26", "--", "sh", "-c", "echo ticket1 >> "+order)
	})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(h.fake, "probe-started")); err == nil {
			break
		}

		time.Sleep(5 * time.Millisecond)
	}

	wg.Go(func() {
		run(filepath.Join(filepath.Dir(h.fake), "remote.sh"), h.lock, "mini", "vm26", "--", "sh", "-c", "echo ticket2 >> "+order)
	})

	wg.Wait()

	if got := strings.TrimSpace(h.read("order")); got != "ticket1\nticket2" {
		t.Errorf("order %q, want ticket1 then ticket2", got)
	}
}
