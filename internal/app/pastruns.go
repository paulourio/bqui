package app

import (
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// Bounds of the job tree's past runs.
const (
	// PastRunWindow is how far back the job tree lists a query's runs:
	// BigQuery keeps a query's anonymous results about as long.
	PastRunWindow = 24 * time.Hour
	// MaxPastRuns caps the past runs listed; older ones in the window
	// are left out (the last node's tooltip says so).
	MaxPastRuns = 20
	// PastRunScan is how many runs are read from the store to keep
	// MaxPastRuns after dropping re-sort and derived-column jobs.
	PastRunScan = 3 * MaxPastRuns
	// MaxPastListings caps the past scripts whose statements the tree
	// holds; PastListers the listings read at once.
	MaxPastListings = 4
	PastListers     = 2
)

// PastRuns keeps, of a query file's runs (newest first, at most
// PastRunScan, as RecentFileRuns reads them), those the job tree lists:
// with a job, started less than PastRunWindow before now, not a re-sort
// or derived-column job; at most MaxPastRuns. cut reports runs left out:
// more than MaxPastRuns kept, or a full scan whose oldest run is still in
// the window, so runs of the window may be left unread.
func PastRuns(runs []store.Run, now time.Time) (past []store.Run, cut bool) {
	since := now.Add(-PastRunWindow)
	cut = len(runs) >= PastRunScan && runs[len(runs)-1].Started.After(since)

	for _, r := range runs {
		// A start after now (the clock moved back) is inside the window.
		if r.JobID == "" || !r.Started.After(since) || IsResort(r.SQL) || IsDerive(r.SQL) {
			continue
		}

		if len(past) == MaxPastRuns {
			return past, true
		}

		past = append(past, r)
	}

	return past, cut
}
