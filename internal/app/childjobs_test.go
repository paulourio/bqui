package app

import (
	"context"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// A scan reads at most MaxChildJobs child jobs: one more is cut, exactly
// that many is not.
func TestEachChildCap(t *testing.T) {
	for _, tc := range []struct {
		n   int
		cut bool
	}{{MaxChildJobs, false}, {MaxChildJobs + 1, true}, {3, false}} {
		be := &childJobs{parent: scriptParent()}
		for range tc.n {
			be.children = append(be.children, &bigquery.JobListJobs{})
		}

		seen := 0

		cut, err := eachChild(context.Background(), be, runRef, func(*bigquery.JobListJobs) bool {
			seen++

			return false
		})
		if err != nil || cut != tc.cut {
			t.Errorf("%d children: cut %v, %v; want %v", tc.n, cut, err, tc.cut)
		}

		if want := min(tc.n, MaxChildJobs); seen != want || be.listed != want {
			t.Errorf("%d children: visited %d, listed %d; want %d", tc.n, seen, be.listed, want)
		}
	}
}

// A visit that returns true stops the scan, and a list error ends it.
func TestEachChildStops(t *testing.T) {
	be := &childJobs{parent: scriptParent()}
	for range 250 {
		be.children = append(be.children, &bigquery.JobListJobs{})
	}

	seen := 0

	cut, err := eachChild(context.Background(), be, runRef, func(*bigquery.JobListJobs) bool {
		seen++

		return seen == 120
	})
	if cut || err != nil || seen != 120 || be.listed != 200 {
		t.Errorf("stop: cut %v, %v, visited %d, listed %d", cut, err, seen, be.listed)
	}

	_, err = eachChild(context.Background(), be, bq.JobRef{Project: "p", JobID: "other"}, func(*bigquery.JobListJobs) bool { return false })
	if err == nil {
		t.Error("a list error was not returned")
	}
}

func TestIsScriptJob(t *testing.T) {
	for _, tc := range []struct {
		j    *bigquery.Job
		want bool
	}{
		{nil, false},
		{&bigquery.Job{}, false},
		{scriptParent(), true},
		{&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{StatementType: "SCRIPT"}}}, true},
		{&bigquery.Job{Statistics: &bigquery.JobStatistics{NumChildJobs: 2}}, true},
		{&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{StatementType: "SELECT"}}}, false},
	} {
		if got := IsScriptJob(tc.j); got != tc.want {
			t.Errorf("IsScriptJob(%+v) = %v", tc.j, got)
		}
	}
}
