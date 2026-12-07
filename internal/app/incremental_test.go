package app

import (
	"context"
	"slices"
	"strconv"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// growing lists n children of "parent" (child i done, except the newest
// when running is set), newest first, counting the pages it serves.
func growing(n int, running bool) *childJobs {
	be := &childJobs{parent: scriptParent()}

	for i := n - 1; i >= 0; i-- {
		state := "DONE"
		if running && i == n-1 {
			state = "RUNNING"
		}

		be.children = append(be.children, &bigquery.JobListJobs{
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "c" + strconv.Itoa(i)},
			State:        state,
			Statistics:   &bigquery.JobStatistics{},
		})
	}

	return be
}

func listedIDs(s Script) []string {
	var out []string
	for _, st := range s.Statements {
		out = append(out, st.Ref.JobID+"#"+strconv.Itoa(st.Number)+":"+st.State)
	}

	return out
}

// A refresh reads only the pages down to the newest child the last
// listing knew finished; the merged listing equals a full one, cut and
// numbered the same. The first listing (the control) reads everything.
func TestRefreshScriptIncremental(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		before, after, wantPages int
	}{
		{250, 300, 1},   // 50 new: one page
		{250, 451, 3},   // 201 new and the stop: three pages
		{900, 1500, 7},  // past the cap: 600 new, cut
		{1200, 1500, 4}, // both cut
	} {
		first := growing(tc.before, true)

		prev, err := LoadScript(ctx, first, runRef, false, int64(tc.before))
		if err != nil {
			t.Fatal(err)
		}

		if first.listed != min(tc.before, MaxChildJobs) {
			t.Errorf("%d: the first listing read %d children", tc.before, first.listed)
		}

		later := growing(tc.after, false)
		pages := &pageCounter{childJobs: later}

		got, err := RefreshScript(ctx, pages, prev, runRef, true, int64(tc.after))
		if err != nil {
			t.Fatal(err)
		}

		full, err := LoadScript(ctx, growing(tc.after, false), runRef, true, int64(tc.after))
		if err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(listedIDs(got), listedIDs(full)) || got.Cut != full.Cut || got.Note() != full.Note() {
			t.Errorf("%d → %d: merged %d statements (cut %v, %q), full %d (cut %v, %q)", tc.before, tc.after,
				len(got.Statements), got.Cut, got.Note(), len(full.Statements), full.Cut, full.Note())
		}

		if pages.pages != tc.wantPages {
			t.Errorf("%d → %d: %d pages read, want %d", tc.before, tc.after, pages.pages, tc.wantPages)
		}
	}
}

// pageCounter counts the pages a listing reads.
type pageCounter struct {
	*childJobs

	pages int
}

func (p *pageCounter) ListJobs(ctx context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	p.pages++

	return p.childJobs.ListJobs(ctx, f)
}

// Past the cap, a refresh numbers the new statements after the kept ones,
// even when the parent's child count it was given lags behind the
// listing (numbering from that count restarted the numbers).
func TestRefreshNumbersWithStaleTotal(t *testing.T) {
	ctx := context.Background()

	prev, err := LoadScript(ctx, growing(1200, true), runRef, false, 1200)
	if err != nil {
		t.Fatal(err)
	}

	got, err := RefreshScript(ctx, growing(1500, true), prev, runRef, false, 1200) // stale count
	if err != nil {
		t.Fatal(err)
	}

	n := len(got.Statements)
	if first, last := got.Statements[0].Number, got.Statements[n-1].Number; first != 501 || last != 1500 {
		t.Errorf("numbers %d…%d, want 501…1500", first, last)
	}

	for i := 1; i < n; i++ {
		if got.Statements[i].Number != got.Statements[i-1].Number+1 {
			t.Fatalf("statement %d numbered %d after %d", i, got.Statements[i].Number, got.Statements[i-1].Number)
		}
	}
}
