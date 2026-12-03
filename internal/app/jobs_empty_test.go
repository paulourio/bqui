package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// scriptedJobsBackend answers ListJobs from a queue of replies.
type scriptedJobsBackend struct {
	FakeBackend
	replies chan jobsReply
}

type jobsReply struct {
	page *bq.JobPage
	err  error
}

func (s *scriptedJobsBackend) ListJobs(ctx context.Context, _ bq.JobFilter) (*bq.JobPage, error) {
	select {
	case r := <-s.replies:
		return r.page, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A reload tells its listener that the list is loading, not empty: the
// pane reads the note inside the changed callback, on every reload path
// (refresh, after a run, Show History), not only a scope switch.
func TestHistoryReloadNotifiesLoading(t *testing.T) {
	be := &scriptedJobsBackend{replies: make(chan jobsReply, 1)}
	posted := make(chan func(), 1)

	var (
		h     *History
		notes []string
	)

	h = NewHistory(be, func(f func()) { posted <- f }, func() { notes = append(notes, h.EmptyNote(len(h.Rows()), false)) })

	for _, all := range []bool{false, true} {
		notes = nil
		h.Reload("p", all)

		if len(notes) != 1 || notes[0] != "Loading jobs…" {
			t.Errorf("Reload(p, %v): the changed callback saw %q, want [\"Loading jobs…\"]", all, notes)
		}

		be.replies <- jobsReply{page: &bq.JobPage{}}

		select {
		case f := <-posted:
			f()
		case <-time.After(5 * time.Second):
			t.Fatal("fetch did not post its reply")
		}
	}

	// Control: without a project nothing loads, and the callback says so.
	notes = nil
	h.Reload("", false)

	if len(notes) != 1 || notes[0] != "Choose a billing project in the status bar to list jobs." {
		t.Errorf("Reload(\"\"): the changed callback saw %q", notes)
	}
}

// TestHistoryEmptyNote walks History through each state the jobs list's
// note names, in the order EmptyNote checks them.
func TestHistoryEmptyNote(t *testing.T) {
	be := &scriptedJobsBackend{replies: make(chan jobsReply, 1)}
	posted := make(chan func(), 1)
	h := NewHistory(be, func(f func()) { posted <- f }, func() {})

	// reply answers the fetch in flight and runs its posted update.
	reply := func(r jobsReply) {
		t.Helper()

		be.replies <- r

		select {
		case f := <-posted:
			f()
		case <-time.After(5 * time.Second):
			t.Fatal("fetch did not post its reply")
		}
	}

	page := func(n int, next string) *bq.JobPage {
		p := &bq.JobPage{NextPageToken: next}
		for range n {
			p.Jobs = append(p.Jobs, &bigquery.JobListJobs{JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "j"}, State: "DONE"})
		}

		return p
	}

	check := func(name string, shown int, filtered bool, want string) {
		t.Helper()

		if got := h.EmptyNote(shown, filtered); got != want {
			t.Errorf("%s: EmptyNote(%d, %v) = %q, want %q", name, shown, filtered, got, want)
		}
	}

	h.Reload("", false)
	check("no project", 0, false, "Choose a billing project in the status bar to list jobs.")

	h.Reload("p", false)
	check("loading", 0, false, "Loading jobs…")
	reply(jobsReply{page: page(0, "")})
	check("mine empty", 0, false, "You have no jobs in p.")

	h.Reload("p", true)
	reply(jobsReply{page: page(0, "")})
	check("project empty", 0, false, "No jobs in p.")

	h.Reload("p", false)
	reply(jobsReply{err: errors.New("boom")})
	check("error", 0, false, "Could not list jobs: boom")

	h.Reload("p", false)
	reply(jobsReply{page: page(2, "2")})
	check("rows shown", 2, false, "")
	check("rows shown, filtered", 1, true, "")
	// More pages exist: the search covered only the loaded jobs.
	check("no match, more pages", 0, true, "No loaded jobs match.")

	// A failed next page leaves the rows and the error, which wins over
	// the search; paging stops until a Reload. While the next page loads
	// for a search, the note says the search goes on.
	h.LoadMore()
	check("searching older jobs", 0, true, "Searching older jobs…")
	check("loading more, no search", 0, false, "Loading jobs…")
	reply(jobsReply{err: errors.New("quota")})
	h.LoadMore()

	if h.Loading() || h.CanLoadMore() || !h.HasMore() {
		t.Fatalf("after a failed page: loading %v, can load more %v, has more %v; want false, false, true",
			h.Loading(), h.CanLoadMore(), h.HasMore())
	}

	check("failed next page", 0, true, "Could not list jobs: quota")

	// At the row cap the search covered the newest MaxHistoryRows.
	h.Reload("p", true)
	reply(jobsReply{page: page(MaxHistoryRows+1, "more")})
	check("no match at the cap", 0, true, "No match in the newest 1,000 jobs.")
}

// A fetch error shows in the note as one bounded line; the tooltip holds
// the rest, bounded too.
func TestHistoryEmptyNoteBoundsErrors(t *testing.T) {
	be := &scriptedJobsBackend{replies: make(chan jobsReply, 1)}
	posted := make(chan func(), 1)
	h := NewHistory(be, func(f func()) { posted <- f }, func() {})

	fail := func(msg string) (note, tip string) {
		t.Helper()

		h.Reload("p", false)
		be.replies <- jobsReply{err: errors.New(msg)}

		select {
		case f := <-posted:
			f()
		case <-time.After(5 * time.Second):
			t.Fatal("fetch did not post its reply")
		}

		return h.EmptyNote(0, false), h.EmptyNoteTip()
	}

	const prefix = "Could not list jobs: "

	for _, c := range []struct {
		name, msg, note, tip string
	}{
		// Control just under the bound: kept whole.
		{"at the bound", strings.Repeat("x", NoteErrorBytes), strings.Repeat("x", NoteErrorBytes), strings.Repeat("x", NoteErrorBytes)},
		{"over the bound", strings.Repeat("x", NoteErrorBytes+1), strings.Repeat("x", NoteErrorBytes) + "…", strings.Repeat("x", NoteErrorBytes+1)},
		{"two lines", "quota\n<html>proxy page</html>", "quota…", "quota\n<html>proxy page</html>"},
		// A cut never splits a rune.
		{"runes", strings.Repeat("é", NoteErrorBytes), strings.Repeat("é", NoteErrorBytes/2) + "…", strings.Repeat("é", NoteErrorBytes)},
		{"huge", strings.Repeat("y", 3*NoteTipBytes), strings.Repeat("y", NoteErrorBytes) + "…", strings.Repeat("y", NoteTipBytes) + "…"},
	} {
		note, tip := fail(c.msg)
		if note != prefix+c.note || tip != c.tip {
			t.Errorf("%s: note %q (%d bytes), tip %d bytes; want %q, %d bytes", c.name, note, len(note), len(tip), prefix+c.note, len(c.tip))
		}
	}
}

// Paging after a failed page is a loop the model refuses: a listener that
// asks for more on every change (as the jobs pane does while a search
// finds nothing) makes one failing call, not one per change. Control:
// when every page succeeds it stops at the row cap.
func TestHistoryPagingStopsAtError(t *testing.T) {
	run := func(t *testing.T, failAt int) (calls, rows int) {
		t.Helper()

		be := &failingPagesBackend{failAt: failAt}
		be.total = 10 * MaxHistoryRows
		l := newUILoop(t)
		idle := make(chan struct{}, 1)

		var h *History

		h = NewHistory(be, l.post, func() {
			if h.CanLoadMore() {
				h.LoadMore()
			}

			if !h.Loading() {
				select {
				case idle <- struct{}{}:
				default:
				}
			}
		})

		l.do(func() { h.Reload("p", true) })

		select {
		case <-idle:
		case <-time.After(10 * time.Second):
			t.Fatal("paging did not settle")
		}

		time.Sleep(50 * time.Millisecond) // any retry would show here

		l.do(func() { rows = len(h.Rows()) })

		return int(be.calls.Load()), rows
	}

	if calls, rows := run(t, 2); calls != 2 || rows != HistoryPage {
		t.Errorf("page 2 fails: %d calls, %d rows; want 2 calls, %d rows", calls, rows, HistoryPage)
	}

	if calls, rows := run(t, 0); calls != MaxHistoryRows/HistoryPage || rows != MaxHistoryRows {
		t.Errorf("all pages succeed: %d calls, %d rows; want %d, %d", calls, rows, MaxHistoryRows/HistoryPage, MaxHistoryRows)
	}
}

// failingPagesBackend serves pagedJobsBackend's pages and fails page
// failAt (1-based; 0 never), counting calls.
type failingPagesBackend struct {
	pagedJobsBackend
	failAt int
	calls  atomic.Int64
}

func (b *failingPagesBackend) ListJobs(ctx context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	if n := b.calls.Add(1); b.failAt > 0 && n >= int64(b.failAt) {
		return nil, errors.New("no such host")
	}

	return b.pagedJobsBackend.ListJobs(ctx, f)
}
