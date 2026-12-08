package app

import (
	"maps"
	"testing"

	"github.com/paulourio/bqui/internal/store"
)

func TestStatePickerSources(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	if got := s.PickerSources(); len(got) != 0 {
		t.Fatalf("before any change: %v", got)
	}

	want := map[string]bool{"jobs": false, "snapshots": true}

	// Blank keys are dropped.
	s.SetPickerSources(map[string]bool{"": true, "jobs": false, "snapshots": true})
	if got := s.PickerSources(); !maps.Equal(got, want) {
		t.Fatalf("after set: %v", got)
	}

	// Mutating the returned map does not affect State.
	got := s.PickerSources()
	got["catalog"] = false
	if cur := s.PickerSources(); !maps.Equal(cur, want) {
		t.Fatalf("returned map aliased internal state: %v", cur)
	}

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	w1, _ := s.Writes()

	// Setting an equivalent map does not trigger another write.
	s.SetPickerSources(map[string]bool{"snapshots": true, "jobs": false})
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	if w2, _ := s.Writes(); w2 != w1 {
		t.Errorf("equivalent map triggered write: %d -> %d", w1, w2)
	}

	// Survives normal relaunch.
	if got := mustOpenState(t, db, false).PickerSources(); !maps.Equal(got, want) {
		t.Fatalf("after relaunch: %v", got)
	}

	// Survives RestoreSafe (crash recovery).
	if _, err := db.MarkLaunch(t.Context(), store.LaunchStarting); err != nil {
		t.Fatal(err)
	}

	safe := mustOpenState(t, db, false)
	if safe.Mode() != RestoreSafe || !maps.Equal(safe.PickerSources(), want) {
		t.Fatalf("safe mode %v: %v", safe.Mode(), safe.PickerSources())
	}

	// Skip launch (RestoreNone) starts with defaults.
	if skip := mustOpenState(t, db, true); len(skip.PickerSources()) != 0 {
		t.Fatalf("skip launch: %v", skip.PickerSources())
	}

	// Reset clears overrides in memory and in the database.
	if err := safe.Reset(); err != nil {
		t.Fatal(err)
	}

	if got := safe.PickerSources(); len(got) != 0 {
		t.Errorf("after Reset: %v", got)
	}

	if got := mustOpenState(t, db, false).PickerSources(); len(got) != 0 {
		t.Errorf("Reset did not reach the database: %v", got)
	}
}
