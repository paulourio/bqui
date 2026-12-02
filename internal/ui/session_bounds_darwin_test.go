//go:build darwin

package ui

import (
	"fmt"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

func TestRecordedRunsBound(t *testing.T) {
	s := &Shell{}

	// Control: up to maxRecordedRuns stay tracked and deduplicate repeat IDs.
	for i := 1; i <= maxRecordedRuns; i++ {
		if !s.markRecorded(i) {
			t.Fatalf("markRecorded(%d) = false, want true", i)
		}
	}

	if len(s.recorded) != maxRecordedRuns {
		t.Fatalf("under bound: len = %d, want %d", len(s.recorded), maxRecordedRuns)
	}

	if s.markRecorded(maxRecordedRuns) {
		t.Fatal("duplicate run ID was recorded twice")
	}

	// Across the bound: oldest IDs are evicted so len never exceeds maxRecordedRuns.
	for i := maxRecordedRuns + 1; i <= maxRecordedRuns+50; i++ {
		if !s.markRecorded(i) {
			t.Fatalf("markRecorded(%d) = false, want true", i)
		}
	}

	if len(s.recorded) != maxRecordedRuns {
		t.Fatalf("over bound: len = %d, want %d", len(s.recorded), maxRecordedRuns)
	}

	if s.recorded[1] {
		t.Error("oldest run ID 1 was not evicted")
	}

	if !s.recorded[maxRecordedRuns+50] {
		t.Error("newest run ID missing after eviction")
	}
}

func TestLastRunsBoundAndStripsPayload(t *testing.T) {
	s := &Shell{}
	t0 := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)

	// Control: up to maxLastRuns stay stored, with SQL/Error stripped.
	for i := range maxLastRuns {
		s.rememberLastRun(fmt.Sprintf("/q/%04d.sql", i), store.Run{
			Started: t0.Add(time.Duration(i) * time.Second),
			State:   "done",
			SQL:     "SELECT * FROM huge_table",
			Error:   "huge error message",
		})
	}

	if len(s.lastRuns) != maxLastRuns {
		t.Fatalf("under bound: len = %d, want %d", len(s.lastRuns), maxLastRuns)
	}

	if got := s.lastRuns["/q/0000.sql"]; got.SQL != "" || got.Error != "" || got.State != "done" {
		t.Fatalf("stored run = %+v, want SQL/Error cleared and State preserved", got)
	}

	// Across the bound: oldest entry is evicted.
	s.rememberLastRun("/q/extra.sql", store.Run{
		Started: t0.Add(time.Duration(maxLastRuns+1) * time.Second),
		State:   "done",
	})

	if len(s.lastRuns) != maxLastRuns {
		t.Fatalf("over bound: len = %d, want %d", len(s.lastRuns), maxLastRuns)
	}

	if _, ok := s.lastRuns["/q/0000.sql"]; ok {
		t.Error("oldest lastRun entry was not evicted")
	}

	if _, ok := s.lastRuns["/q/extra.sql"]; !ok {
		t.Error("newest lastRun entry missing")
	}
}
