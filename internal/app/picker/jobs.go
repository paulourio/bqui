package picker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// jobTexts indexes the first full text available for each remote identity.
// Rows without a remote job ID can only be identified by their SQLite row ID.
func jobTexts(rows []app.JobRow) map[bq.JobRef]string {
	var texts map[bq.JobRef]string
	for _, row := range rows {
		if row.Ref.JobID != "" && row.SQL != "" && texts[row.Ref] == "" {
			if texts == nil {
				texts = make(map[bq.JobRef]string)
			}
			texts[row.Ref] = row.SQL
		}
	}
	return texts
}

// Remote job bounds: the zero window lists one History page, as History's
// first load does; a time window lists up to windowPages pages of it. The
// whole fetch has remoteTimeout. Every fetch but the session's first waits
// remoteDelay before it calls jobs.list, so typing "past:30d" one key at a
// time fetches once.
const (
	windowPages   = 4
	remoteTimeout = 10 * time.Second
	remoteDelay   = catalogLiveDelay
)

// jobRemoteKey builds the jobs.list key for Telescope's parsed grammar: its
// creation-time window, server-side stateFilter, and allUsers scope (elevated
// to true when the prompt explicitly filters by u:/user: so searching other
// users' jobs works without first visiting History's Project jobs scope).
func (s *Session) jobRemoteKey(g *grammar) remoteKey {
	states, impossible := g.jobs.StateFilter()

	return remoteKey{
		window:     g.window(),
		states:     strings.Join(states, ","),
		allUsers:   s.opts.Filter.AllUsers || g.jobs.HasUserFilter(),
		impossible: impossible,
	}
}

// remoteFor returns the jobs.list fetch for key and makes it current:
// the current fetch when its key matches; the default fetch, or the previous
// one, when they match; else a new fetch. The fetch it replaces is cancelled
// at once when it has not called jobs.list yet, and otherwise keeps running
// until a newer fetch calls jobs.list (fetchJobs).
func (s *Session) remoteFor(key remoteKey) *remoteFetch {
	j := &s.jobs
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cur != nil && j.cur.key == key {
		return j.cur
	}
	isZero := key.isDefault(s.opts.Filter.AllUsers)
	var f *remoteFetch
	switch {
	case isZero && j.zero != nil:
		f = j.zero
	case j.prev != nil && j.prev.key == key && !j.prev.cancelled:
		f = j.prev
	default:
		ctx, cancel := context.WithCancel(s.ctx)
		f = &remoteFetch{
			key: key, at: s.opts.Now(), done: make(chan struct{}), cancel: cancel,
			delayed: j.made || !isZero,
		}
		j.made = true
		if isZero {
			j.zero = f
		}
		s.tasks.Go(func() { s.fetchJobs(ctx, f) })
	}
	if old := j.cur; old != nil && old != f {
		switch {
		case old == j.zero:
			// The default fetch is kept on its own; prev still holds the last
			// filtered fetch, which the next start cancels.
		case old.started:
			// old supersedes prev: cancel prev now, so at most one
			// filtered jobs.list runs besides the current fetch.
			if p := j.prev; p != nil && p != old && p != f && p != j.zero && !p.cancelled {
				p.cancel()
				p.cancelled = true
			}
			j.prev = old
		default:
			j.drop(old)
		}
	}
	j.cur = f
	return f
}

// drop cancels f, a fetch that has not called jobs.list. j.mu is held.
func (j *jobState) drop(f *remoteFetch) {
	f.cancel()
	f.cancelled = true
	if j.zero == f {
		j.zero = nil
	}
	if j.prev == f {
		j.prev = nil
	}
}

// start marks f as calling jobs.list, unless it was replaced while it
// waited, and cancels the earlier filtered fetch it replaces. The default
// fetch is kept: it is one page, reused whenever filters are cleared.
//
// It returns the fetch it cancelled, if any, so f can wait for it to end
// before calling jobs.list: one filtered call at a time.
func (s *Session) start(f *remoteFetch) (replaced *remoteFetch, ok bool) {
	j := &s.jobs
	j.mu.Lock()
	defer j.mu.Unlock()
	if f.cancelled {
		return nil, false
	}
	f.started = true
	if p := j.prev; p != nil && p != f && p != j.zero {
		p.cancel()
		p.cancelled = true
		replaced = p
	}
	return replaced, true
}

// fetches returns the fetches whose SQL previews may read: the current,
// the previous and the zero window's, newest first.
func (s *Session) fetches() []*remoteFetch {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	var out []*remoteFetch
	for _, f := range []*remoteFetch{s.jobs.cur, s.jobs.prev, s.jobs.zero} {
		if f != nil && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// fetchJobs lists the History jobs matching f.key, resolved at f.at, within the
// bounds above. An empty window or impossible state lists nothing.
func (s *Session) fetchJobs(ctx context.Context, f *remoteFetch) {
	defer close(f.done)
	if s.opts.Jobs == nil || s.opts.Filter.Project == "" || f.key.window.Empty() || f.key.impossible {
		return
	}
	if !s.waitForFetchTurn(ctx, f) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	s.listJobPages(ctx, f)
	f.sql = jobTexts(f.rows)
}

func (s *Session) waitForFetchTurn(ctx context.Context, f *remoteFetch) bool {
	if f.delayed {
		timer := time.NewTimer(remoteDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
	replaced, ok := s.start(f)
	if !ok {
		return false
	}
	if replaced != nil {
		// A cancelled call returns at once; remoteTimeout bounds it anyway.
		select {
		case <-ctx.Done():
			return false
		case <-replaced.done:
		}
	}
	return true
}

func (s *Session) listJobPages(ctx context.Context, f *remoteFetch) {
	pages, limit := 1, app.HistoryPage
	if !f.key.isDefault(s.opts.Filter.AllUsers) {
		pages, limit = windowPages, app.HistorySearchPage
	}
	filter := s.opts.Filter
	filter.AllUsers = f.key.allUsers
	if f.key.states != "" {
		filter.States = strings.Split(f.key.states, ",")
	}
	filter.Limit = limit
	filter.Fields = bq.HistoryJobFields
	filter.MinCreation, filter.MaxCreation = f.key.window.Bounds(f.at)
	elevatedAllUsers := f.key.allUsers && !s.opts.Filter.AllUsers
	for i := range pages {
		page, err := s.opts.Jobs.ListJobs(ctx, filter)
		// If u: elevated allUsers and the account lacks bigquery.jobs.listAll,
		// fall back once to the caller's own jobs instead of failing.
		if i == 0 && elevatedAllUsers && bq.IsForbidden(err) {
			filter.AllUsers = false
			elevatedAllUsers = false
			page, err = s.opts.Jobs.ListJobs(ctx, filter)
		}
		f.err = err
		if page == nil {
			break
		}
		for _, job := range page.Jobs[:min(len(page.Jobs), limit)] {
			f.rows = append(f.rows, app.JobRowFromList(job))
		}
		f.partial = page.NextPageToken != "" || len(page.Jobs) > limit
		if err != nil || page.NextPageToken == "" || ctx.Err() != nil {
			break
		}
		filter.PageToken = page.NextPageToken
	}
}

func searchJob(m *matcher, row app.JobRow, runID int64, out *sendHits) {
	key := Key{Source: Jobs, Project: row.Ref.Project, Dataset: row.Ref.Location, Name: row.Ref.JobID}
	title := key.Name
	if title == "" {
		if runID == 0 {
			return
		}
		key.ID = runID
		title = fmt.Sprintf("Local run %d", runID)
	}
	if !m.g.keepJob(&row) {
		return
	}
	makeHit := func(field Field) Hit {
		place := row.Ref.Project
		if row.Ref.Location != "" {
			place += " · " + row.Ref.Location
		}
		return Hit{Key: key, RunID: runID, Title: title, Place: place, Detail: "Job · " + row.Ref.Project + " · " + row.State, JobType: row.Type, Field: field}
	}
	if m.names() {
		qual := title
		if key.Project != "" {
			qual = key.Project + "." + title
		}
		if score := nameScore(m, title, qual); score > 0 {
			h := makeHit(NameField)
			h.Score = score
			out.add(h)
		}
	}
	if m.sql() && row.SQL != "" {
		if span, ok := m.locateLines(out.ctx, row.SQL); ok {
			out.add(fillMatchedLine(row.SQL, makeHit(SQLField), span))
		}
	}
	if m.metadata() {
		meta := strings.Join([]string{row.User, row.Account, row.Type, row.Statement, row.State, row.Ref.Project, row.Ref.Location, row.Error}, " ")
		if span, ok := m.locateLines(out.ctx, meta); ok {
			out.add(fillMatchedLine(meta, makeHit(MetadataField), span))
		}
	}
}

// The retained runs schema predates Telescope. At the limit, trimming a partial
// UTF-8 rune can leave up to three unused bytes without recording a flag.
func possibleRunPrefix(text string) bool { return len(text) >= store.MaxRunTextBytes-(utf8.UTFMax-1) }

func (s *Session) searchJobPage(m *matcher, rows []app.JobRow, out *sendHits) error {
	for _, row := range rows {
		if err := out.ctx.Err(); err != nil {
			return err
		}
		row.SQL = s.loadedJobText(row.Ref)
		searchJob(m, row, 0, out)
	}
	return nil
}

func (s *Session) localJobHits(m *matcher, out *sendHits) error {
	if s.reader == nil {
		return nil
	}
	short := false
	// q: and -q: read the run's SQL even when the search does not.
	withSQL := m.sql() || len(m.g.sql) > 0
	cut, err := s.reader.WalkRuns(out.ctx, withSQL, m.metadata(), func(r store.PickerRun) bool {
		ref := bq.JobRef{Project: r.Project, Location: r.Location, JobID: r.JobID}
		sql := r.SQL
		if loaded := s.loadedJobText(ref); loaded != "" {
			// This listing already supplies the full body for the same
			// job: filter on it, and leave the SQL hit to that listing.
			if !m.g.keepSQL(ref.JobID, loaded) {
				return true
			}
			sql = ""
		} else if !m.sql() && !m.g.keepSQL(ref.JobID, sql) {
			return true
		}
		if m.sql() {
			short = short || possibleRunPrefix(sql)
		} else {
			sql = "" // read for q: only; no SQL hit outside SQL search
		}
		row := app.LocalJobRow(app.LocalRun{
			Project: r.Project, Location: r.Location, JobID: r.JobID, State: r.State, User: r.User,
			SQL: sql, Error: r.Error, Started: r.Taken, Elapsed: r.Elapsed,
		})
		searchJob(m, row, r.ID, out)
		return true
	})
	if cut {
		out.flush("Local run coverage is partial")
	}
	if short {
		out.flush("Some local run SQL may be truncated")
	}
	return err
}

func (s *Session) searchJobs(ctx context.Context, m *matcher, f *remoteFetch, out *sendHits) error {
	if err := s.searchJobPage(m, s.opts.Loaded, out); err != nil {
		return err
	}
	if err := s.localJobHits(m, out); err != nil && ctx.Err() == nil {
		out.flush(err.Error())
	}
	out.flush("")
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.done:
	}
	if f.partial {
		out.flush("Remote History coverage is partial")
	}
	if err := s.searchJobPage(m, f.rows, out); err != nil {
		return err
	}
	if errors.Is(f.err, context.Canceled) {
		return nil
	}
	return f.err
}
