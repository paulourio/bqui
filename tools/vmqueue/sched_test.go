package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func tk(id string, hosts ...string) Ticket { return Ticket{ID: id, Hosts: hosts} }

func guest(os string, freeMB int) *HostInfo {
	return &HostInfo{OS: os, VM: true, FreeMB: freeMB, GUI: true, WS: true, WSChecked: true}
}

func TestPickOrder(t *testing.T) {
	slots := map[string]Slot{
		"mini": {Host: "mini", Info: &HostInfo{OS: "27.0", FreeMB: 9000, GUI: true, WS: true}},
		"vm1":  {Host: "vm1", Info: guest("27.0", 2000)},
		"vm26": {Host: "vm26", Info: guest("26.1", 900)},
	}
	all := []string{"mini", "vm1", "vm26"}

	q := []Ticket{tk("1", all...), tk("2", all...), tk("3", all...), tk("4", all...)}
	for id, want := range map[string]string{"1": "mini", "2": "vm1", "3": "vm26", "4": ""} {
		if got, _ := Pick(q, slots, id); got != want {
			t.Errorf("ticket %s: %q, want %q", id, got, want)
		}
	}

	// A busy slot goes to nobody; the oldest ticket takes the next.
	busy := map[string]Slot{"mini": {Host: "mini", Busy: true}, "vm1": slots["vm1"], "vm26": slots["vm26"]}
	if got, _ := Pick(q, busy, "1"); got != "vm1" {
		t.Errorf("busy mini: ticket 1 got %q", got)
	}

	// A pinned older ticket does not hold back a younger one that fits
	// a slot it cannot use.
	pinned := []Ticket{tk("1", "mini"), tk("2", all...)}
	if got, _ := Pick(pinned, busy, "2"); got != "vm1" {
		t.Errorf("pinned older ticket: ticket 2 got %q", got)
	}

	// An --all ticket at the head holds back everyone behind it.
	allT := Ticket{ID: "1", Hosts: all, All: true}
	if _, ok := Pick([]Ticket{allT, tk("2", all...)}, slots, "2"); ok {
		t.Error("ticket behind an --all ticket started")
	}

	if _, ok := Pick([]Ticket{allT, tk("2", all...)}, slots, "1"); !ok {
		t.Error("--all ticket at the head did not start")
	}

	if _, ok := Pick([]Ticket{tk("0", all...), {ID: "1", Hosts: all, All: true}}, slots, "1"); ok {
		t.Error("--all ticket started behind an older ticket")
	}
}

func TestPickNeeds(t *testing.T) {
	slots := map[string]Slot{
		"mini": {Host: "mini", Info: &HostInfo{OS: "27.0", FreeMB: 9000, GUI: true, WS: true}},
		"vm1":  {Host: "vm1", Info: guest("27.0", 2000)},
		"vm26": {Host: "vm26", Info: guest("26.1", 900)},
		"new":  {Host: "new"}, // never checked
	}
	all := []string{"mini", "vm1", "vm26", "new"}

	for _, c := range []struct {
		need string
		disk int
		want string
	}{
		{"mini", 0, "mini"},
		{"macos26", 0, "vm26"},
		{"vm1", 0, "vm1"},
		{"macos25", 0, ""},
		{"", 0, "mini"},
	} {
		tt := Ticket{ID: "1", Hosts: all, Need: c.need, DiskMB: c.disk}
		if got, _ := Pick([]Ticket{tt}, slots, "1"); got != c.want {
			t.Errorf("need %q: %q, want %q", c.need, got, c.want)
		}
	}

	// Low disk: the Mini is skipped outright; a guest is tried (it gets
	// a clean-up) unless it was cleaned lately.
	low := map[string]Slot{
		"mini": {Host: "mini", Info: &HostInfo{OS: "27.0", FreeMB: 500, GUI: true, WS: true}},
		"vm26": {Host: "vm26", Info: guest("26.1", 500), Cleaned: true},
		"vm1":  {Host: "vm1", Info: guest("27.0", 500)},
	}
	tt := Ticket{ID: "1", Hosts: []string{"mini", "vm26", "vm1"}, DiskMB: 1024}

	if got, _ := Pick([]Ticket{tt}, low, "1"); got != "vm1" {
		t.Errorf("low disk: %q, want vm1", got)
	}

	if why := Unfit(Ticket{Hosts: []string{"mini", "vm26"}, DiskMB: 1024}, low); len(why) != 2 || !strings.Contains(why[0], "500 MB free") {
		t.Errorf("Unfit: %q", why)
	}

	// A down slot is nobody's.
	if got, _ := Pick([]Ticket{tk("1", "vm1")}, map[string]Slot{"vm1": {Host: "vm1", Down: true}}, "1"); got != "" {
		t.Errorf("down slot taken: %q", got)
	}

	if ValidNeed("macos26", nil) != nil || ValidNeed("mini", nil) != nil || ValidNeed("vm1", []string{"vm1"}) != nil {
		t.Error("valid needs refused")
	}

	if ValidNeed("macosX", nil) == nil || ValidNeed("vm9", []string{"vm1"}) == nil {
		t.Error("invalid needs accepted")
	}
}

func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	ok := HostInfo{OS: "27.0", VM: true, FreeMB: 5000, GUI: true, WS: true, WSChecked: true}
	job := Ticket{DiskMB: 1024}

	with := func(f func(*HostInfo)) HostInfo { h := ok; f(&h); return h }

	for _, c := range []struct {
		name string
		hi   HostInfo
		st   SlotState
		mini bool
		want Action
	}{
		{"healthy", ok, SlotState{}, false, Use},
		{"pre-ws cached HostInfo", with(func(h *HostInfo) { h.WS = false; h.WSChecked = false }), SlotState{}, false, Use},
		{"no GUI guest", with(func(h *HostInfo) { h.GUI = false }), SlotState{}, false, Restart},
		{"no GUI guest after 2 failed restarts", with(func(h *HostInfo) { h.GUI = false }), SlotState{Restarts: 2}, false, MarkDown},
		{"no GUI Mini", with(func(h *HostInfo) { h.GUI = false; h.VM = false }), SlotState{}, true, MarkDown},
		{"no GUI Mini via alias (mini=false, VM=false)", with(func(h *HostInfo) { h.GUI = false; h.VM = false }), SlotState{}, false, MarkDown},
		{"no WS guest", with(func(h *HostInfo) { h.WS = false }), SlotState{}, false, Restart},
		{"no WS guest after 2 failed restarts", with(func(h *HostInfo) { h.WS = false }), SlotState{Restarts: 2}, false, MarkDown},
		{"no WS Mini", with(func(h *HostInfo) { h.WS = false; h.VM = false }), SlotState{}, true, MarkDown},
		{"no WS Mini via alias (mini=false, VM=false)", with(func(h *HostInfo) { h.WS = false; h.VM = false }), SlotState{}, false, MarkDown},
		{"unreachable guest", HostInfo{Err: "exit status 255"}, SlotState{}, false, Restart},
		{"unreachable Mini", HostInfo{Err: "exit status 255"}, SlotState{}, true, MarkDown},
		{"leftover on guest", with(func(h *HostInfo) { h.Leftover = "123 bqui" }), SlotState{}, false, Restart},
		{"leftover on Mini", with(func(h *HostInfo) { h.Leftover = "123 bqui"; h.VM = false }), SlotState{}, true, Use},
		{"leftover on Mini via alias", with(func(h *HostInfo) { h.Leftover = "123 bqui"; h.VM = false }), SlotState{}, false, Use},
		{"low disk guest", with(func(h *HostInfo) { h.FreeMB = 900 }), SlotState{}, false, Clean},
		{"low disk guest cleaned lately", with(func(h *HostInfo) { h.FreeMB = 900 }), SlotState{CleanedAt: now.Add(-time.Minute)}, false, Skip},
		{"low disk Mini", with(func(h *HostInfo) { h.FreeMB = 900; h.VM = false }), SlotState{}, true, Skip},
		{"low disk Mini via alias", with(func(h *HostInfo) { h.FreeMB = 900; h.VM = false }), SlotState{}, false, Skip},
		{"down", ok, SlotState{DownUntil: now.Add(time.Minute), Reason: "x"}, false, Skip},
		{"down expired", ok, SlotState{DownUntil: now.Add(-time.Minute)}, false, Use},
	} {
		if got := Decide(job, c.hi, c.st, c.mini, now); got.Action != c.want {
			t.Errorf("%s: %v (%s), want %v", c.name, got.Action, got.Why, c.want)
		}
	}

	if d := Decide(job, HostInfo{GUI: false, OS: "27.0", FreeMB: 9000}, SlotState{}, true, now); !strings.Contains(d.Why, "never restarted") {
		t.Errorf("Mini message: %q", d.Why)
	}
}

func TestQueueDropsDeadTickets(t *testing.T) {
	dir := t.TempDir()
	sp := Spool{Dir: dir + "/lk.queue", Lock: dir + "/lk", Default: "mini"}

	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for _, tt := range []Ticket{
		{ID: NewID(now, 2), PID: os.Getpid(), Hosts: []string{"a"}},
		{ID: NewID(now.Add(-time.Second), 1), PID: dead.Process.Pid, Hosts: []string{"a"}},
		{ID: NewID(now.Add(time.Second), 3), PID: os.Getpid(), Hosts: []string{"a"}},
	} {
		if err := sp.Enqueue(tt); err != nil {
			t.Fatal(err)
		}
	}

	q := sp.Queue()
	if len(q) != 2 || q[0].ID != NewID(now, 2) || q[1].ID != NewID(now.Add(time.Second), 3) {
		t.Fatalf("queue %+v", q)
	}

	if len(sp.Queue()) != 2 {
		t.Error("dead ticket came back")
	}
}

func TestParseHealth(t *testing.T) {
	hi := parseHealth("free=2097152\nos=26.1\nvm=1\ngui=0\nws=0\nleft=12 bqui;13 x.test;", nil)
	if hi.Err != "" || hi.FreeMB != 2048 || hi.OS != "26.1" || !hi.VM || hi.GUI || hi.WS || hi.Leftover != "12 bqui;13 x.test" {
		t.Errorf("%+v", hi)
	}

	ok := parseHealth("free=4194304\nos=27.0\nvm=1\ngui=1\nws=1\nleft=\n", nil)
	if ok.Err != "" || !ok.GUI || !ok.WS {
		t.Errorf("healthy: %+v", ok)
	}

	if missing := parseHealth("free=4194304\nos=27.0\nvm=1\ngui=1\nleft=\n", nil); missing.Err == "" {
		t.Error("missing ws= parsed without error")
	}

	if dup := parseHealth("free=4194304\nos=27.0\nos=27.0\nvm=1\ngui=1\nleft=\n", nil); dup.Err == "" {
		t.Error("duplicate key masking missing ws= parsed without error")
	}

	if badFlag := parseHealth("free=4194304\nos=27.0\nvm=1\ngui=1\nws=maybe\nleft=\n", nil); badFlag.Err == "" {
		t.Error("invalid ws= flag parsed without error")
	}

	if validRemoteDir("bqui-dev-wt") != nil {
		t.Error("valid --remote-dir rejected")
	}

	for _, bad := range []string{".", "../x", "/abs", "~/home", "a b", "a;rm"} {
		if validRemoteDir(bad) == nil {
			t.Errorf("unsafe --remote-dir %q accepted", bad)
		}
	}

	if hi := parseHealth("garbage", nil); hi.Err == "" {
		t.Error("garbage parsed")
	}
}
