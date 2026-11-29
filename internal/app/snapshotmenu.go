package app

import (
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/store"
)

const (
	snapshotTitleRunes = 40
	// SnapshotsOffNote is the Snapshots submenu's only item when the keep
	// setting is 0.
	SnapshotsOffNote = "Snapshots are off ([ui.snapshots] keep = 0)"
	// SnapshotsErrorNote is shown when the snapshots could not be listed.
	SnapshotsErrorNote = "Could not list snapshots"
)

// SnapshotsEmptyNote is the Snapshots submenu's only item for a query
// without snapshots: how to take one, naming saveKey (the Save command's
// shortcut, such as "⌘S"; "" when it has none), or SnapshotsOffNote when
// keep is 0.
func SnapshotsEmptyNote(keep int, saveKey string) string {
	if keep <= 0 {
		return SnapshotsOffNote
	}

	save := "File ▸ Save"
	if saveKey != "" {
		save = saveKey
	}

	return "No snapshots yet — run or save (" + save + ") the query to take one"
}

// SnapshotEntry is one item of a query's Snapshots submenu. ID 0 is a
// disabled note.
type SnapshotEntry struct {
	ID    int64
	Title string
	Taken time.Time
}

// SnapshotEntries builds the Snapshots submenu: one entry per snapshot in
// list order, or a single note when err is set or the list is empty (the
// empty note, from SnapshotsEmptyNote).
func SnapshotEntries(list []store.Snapshot, err error, now time.Time, empty string) []SnapshotEntry {
	if err != nil {
		return []SnapshotEntry{{Title: SnapshotsErrorNote}}
	}

	if len(list) == 0 {
		return []SnapshotEntry{{Title: empty}}
	}

	out := make([]SnapshotEntry, 0, len(list))

	for _, s := range list {
		source := "Saved"
		if s.Source == store.SnapshotRun {
			source = "Run"
		}

		title := SnapshotTime(s.Taken, now) + " · " + source + " · " + cutTitle(s.Preview, snapshotTitleRunes)
		if s.Lines > 1 {
			title += fmt.Sprintf(" (%d lines)", s.Lines)
		}

		out = append(out, SnapshotEntry{ID: s.ID, Title: title, Taken: s.Taken})
	}

	return out
}

// SnapshotTime labels when a snapshot was taken, in now's location:
// "Today 14:05", "Yesterday 14:05", "Mon 14:05" within six days,
// "Nov 3, 14:05" earlier in the same year, and "Nov 3, 2025" before it. A
// time after now (clock skew) uses one of the last two forms.
func SnapshotTime(t, now time.Time) string {
	t = t.In(now.Location())
	clock := t.Format("15:04")

	if !t.After(now) {
		day := func(x time.Time) time.Time { return time.Date(x.Year(), x.Month(), x.Day(), 0, 0, 0, 0, x.Location()) }
		days := int(day(now).Sub(day(t)).Round(24*time.Hour) / (24 * time.Hour))

		switch {
		case days == 0:
			return "Today " + clock
		case days == 1:
			return "Yesterday " + clock
		case days <= 6:
			return t.Format("Mon") + " " + clock
		}
	}

	if t.Year() == now.Year() {
		return t.Format("Jan 2, ") + clock
	}

	return t.Format("Jan 2, 2006")
}

// cutTitle cuts s to at most n runes, appending "…" when it cuts.
func cutTitle(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}

	i := 0
	for cut := range s {
		if i == n {
			return s[:cut] + "…"
		}

		i++
	}

	return s
}
