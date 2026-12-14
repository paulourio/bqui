package app

import (
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

func TestPastRuns(t *testing.T) {
	now := time.Date(2026, 12, 10, 14, 32, 0, 0, time.UTC)
	run := func(job string, age time.Duration, sql string) store.Run {
		return store.Run{JobID: job, Started: now.Add(-age), SQL: sql, State: "done"}
	}

	ids := func(runs []store.Run) []string {
		var out []string
		for _, r := range runs {
			out = append(out, r.JobID)
		}

		return out
	}

	runs := []store.Run{
		run("future", -time.Minute, "SELECT 1"), // the clock moved back: kept
		run("", time.Minute, "SELECT 1"),        // no job: dropped
		run("resort", 2*time.Minute, "-- bqui: re-sort of job p:US.j by a DESC\nSELECT 1"),
		run("kept", PastRunWindow-time.Millisecond, "SELECT 1"),
		run("old", PastRunWindow+time.Millisecond, "SELECT 1"),
	}
	if !IsResort(runs[2].SQL) {
		t.Fatalf("the re-sort fixture is not a re-sort: %q", runs[2].SQL)
	}

	past, cut := PastRuns(runs, now)
	if got := ids(past); len(got) != 2 || got[0] != "future" || got[1] != "kept" || cut {
		t.Errorf("past = %v, cut %v; want [future kept], false", got, cut)
	}

	many := func(n int) []store.Run {
		out := make([]store.Run, n)
		for i := range out {
			out[i] = run("j"+strconv.Itoa(i), time.Duration(i)*time.Minute, "SELECT 1")
		}

		return out
	}

	// Control: exactly MaxPastRuns is no cut.
	if past, cut := PastRuns(many(MaxPastRuns), now); len(past) != MaxPastRuns || cut {
		t.Errorf("at the cap: %d runs, cut %v", len(past), cut)
	}

	if past, cut := PastRuns(many(MaxPastRuns+1), now); len(past) != MaxPastRuns || !cut || past[0].JobID != "j0" {
		t.Errorf("over the cap: %d runs, cut %v", len(past), cut)
	}

	// A full scan may have left runs of the window unread.
	full := many(PastRunScan)
	for i := range full[:PastRunScan-1] {
		full[i].JobID = "" // all dropped but the last
	}

	if past, cut := PastRuns(full, now); len(past) != 1 || !cut {
		t.Errorf("full scan: %d runs, cut %v", len(past), cut)
	}

	// A full scan whose oldest run is already outside the window read
	// every run of the window: no cut.
	full[PastRunScan-1].Started = now.Add(-PastRunWindow - time.Minute)
	if past, cut := PastRuns(full, now); len(past) != 0 || cut {
		t.Errorf("full scan ending outside the window: %d runs, cut %v", len(past), cut)
	}

	full[PastRunScan-2].JobID = "in"
	if past, cut := PastRuns(full, now); len(past) != 1 || cut {
		t.Errorf("full scan ending outside the window, one kept: %d runs, cut %v", len(past), cut)
	}
}
