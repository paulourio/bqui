package app

import (
	"context"
	"errors"
	"strings"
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

	// A failed next page leaves the rows and the error; loading again
	// keeps the error until the reply: the error wins over loading and
	// over the search.
	h.LoadMore()
	reply(jobsReply{err: errors.New("quota")})
	h.LoadMore()

	if !h.Loading() || h.Err() == nil {
		t.Fatalf("setup: loading=%v err=%v, want both", h.Loading(), h.Err())
	}

	check("error while loading", 0, true, "Could not list jobs: quota")
	reply(jobsReply{page: page(0, "")})
	check("recovered, no match", 0, true, "No jobs match.")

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
