package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

func TestSnapshotTime(t *testing.T) {
	zone := time.FixedZone("BRT", -3*3600)
	now := time.Date(2026, 11, 29, 16, 30, 0, 0, zone) // a Sunday

	cases := []struct {
		t    time.Time
		want string
	}{
		{time.Date(2026, 11, 29, 14, 5, 0, 0, zone), "Today 14:05"},
		{time.Date(2026, 11, 29, 0, 0, 0, 0, zone), "Today 00:00"},
		{time.Date(2026, 11, 28, 23, 59, 0, 0, zone), "Yesterday 23:59"},
		{time.Date(2026, 11, 26, 9, 0, 0, 0, zone), "Thu 09:00"},
		{time.Date(2026, 11, 23, 9, 0, 0, 0, zone), "Mon 09:00"},
		{time.Date(2026, 11, 22, 9, 0, 0, 0, zone), "Nov 22, 09:00"},
		{time.Date(2026, 3, 3, 9, 0, 0, 0, zone), "Mar 3, 09:00"},
		{time.Date(2025, 11, 3, 9, 0, 0, 0, zone), "Nov 3, 2025"},
		{time.Date(2026, 11, 29, 17, 0, 0, 0, zone), "Nov 29, 17:00"},       // future: absolute
		{time.Date(2026, 11, 29, 17, 5, 0, 0, time.UTC), "Today 14:05"},     // in now's zone
		{time.Date(2027, 1, 2, 0, 0, 0, 0, zone), "Jan 2, 2027"},            // future year
		{time.Date(2026, 11, 29, 16, 30, 0, 0, zone), "Today 16:30"},        // exactly now
		{time.Date(2026, 11, 29, 2, 59, 0, 0, time.UTC), "Yesterday 23:59"}, // UTC day differs
	}

	for _, c := range cases {
		if got := SnapshotTime(c.t, now); got != c.want {
			t.Errorf("SnapshotTime(%v) = %q, want %q", c.t, got, c.want)
		}
	}
}

func TestSnapshotEntries(t *testing.T) {
	now := time.Date(2026, 11, 29, 16, 30, 0, 0, time.UTC)
	long := strings.Repeat("é", 45)

	list := []store.Snapshot{
		{ID: 3, Taken: now.Add(-time.Hour), Source: store.SnapshotRun, Lines: 12, Preview: "SELECT order_id FROM orders"},
		{ID: 2, Taken: now.Add(-25 * time.Hour), Source: store.SnapshotSave, Lines: 1, Preview: long},
	}

	got := SnapshotEntries(list, nil, now, "empty")
	want := []SnapshotEntry{
		{ID: 3, Title: "Today 15:30 · Run · SELECT order_id FROM orders (12 lines)", Taken: list[0].Taken},
		{ID: 2, Title: "Yesterday 15:30 · Saved · " + strings.Repeat("é", 40) + "…", Taken: list[1].Taken},
	}

	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	if e := SnapshotEntries(nil, nil, now, "empty"); len(e) != 1 || e[0].ID != 0 || e[0].Title != "empty" {
		t.Errorf("empty = %+v", e)
	}

	if e := SnapshotEntries(list, errors.New("busy"), now, "empty"); len(e) != 1 || e[0].ID != 0 || e[0].Title != SnapshotsErrorNote {
		t.Errorf("error = %+v", e)
	}

	if cutTitle(strings.Repeat("a", 40), 40) != strings.Repeat("a", 40) {
		t.Error("cutTitle cut a title at the limit")
	}
}

// TestSnapshotsEmptyNote checks that the empty note names the Save
// shortcut the keymap gives (not a fixed ⌘S) and says when snapshots are
// off.
func TestSnapshotsEmptyNote(t *testing.T) {
	cases := []struct {
		keep int
		key  string
		want string
	}{
		{20, "⌘S", "No snapshots yet — run or save (⌘S) the query to take one"},
		{20, "⌃⌥S", "No snapshots yet — run or save (⌃⌥S) the query to take one"},
		{20, "", "No snapshots yet — run or save (File ▸ Save) the query to take one"},
		{0, "⌘S", SnapshotsOffNote},
	}

	for _, c := range cases {
		if got := SnapshotsEmptyNote(c.keep, c.key); got != c.want {
			t.Errorf("SnapshotsEmptyNote(%d, %q) = %q, want %q", c.keep, c.key, got, c.want)
		}
	}
}
