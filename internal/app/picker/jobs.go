package picker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/search"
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
// whole fetch has remoteTimeout, and a window waits remoteDelay first, so
// typing "past:30d" one key at a time fetches once.
const (
	windowPages   = 4
	remoteTimeout = 10 * time.Second
	remoteDelay   = catalogLiveDelay
)

// remoteFor returns the jobs.list fetch for window: the current one when
// its window matches, else a new one, started now, which cancels the
// current fetch and keeps it as the previous one.
func (s *Session) remoteFor(window search.Window) *remoteFetch {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if f := s.jobs.cur; f != nil && f.window == window {
		return f
	}
	if f := s.jobs.cur; f != nil {
		f.cancel()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	f := &remoteFetch{window: window, at: s.opts.Now(), done: make(chan struct{}), cancel: cancel}
	s.jobs.prev, s.jobs.cur = s.jobs.cur, f
	s.tasks.Go(func() { s.fetchJobs(ctx, f) })
	return f
}

// fetches returns the current and previous fetches, newest first.
func (s *Session) fetches() []*remoteFetch {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	var out []*remoteFetch
	for _, f := range []*remoteFetch{s.jobs.cur, s.jobs.prev} {
		if f != nil {
			out = append(out, f)
		}
	}
	return out
}

// fetchJobs lists the History jobs created in f's window, resolved at f.at,
// within the bounds above. A window no time fits lists nothing.
func (s *Session) fetchJobs(ctx context.Context, f *remoteFetch) {
	defer close(f.done)
	if s.opts.Jobs == nil || s.opts.Filter.Project == "" || f.window.Empty() {
		return
	}
	pages := 1
	if !f.window.IsZero() {
		pages = windowPages
		timer := time.NewTimer(remoteDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	ctx, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	filter := s.opts.Filter
	filter.Limit = app.HistoryPage
	filter.MinCreation, filter.MaxCreation = f.window.Bounds(f.at)
	for range pages {
		page, err := s.opts.Jobs.ListJobs(ctx, filter)
		f.err = err
		if page == nil {
			break
		}
		for _, job := range page.Jobs[:min(len(page.Jobs), app.HistoryPage)] {
			f.rows = append(f.rows, app.JobRowFromList(job))
		}
		f.partial = page.NextPageToken != "" || len(page.Jobs) > app.HistoryPage
		if err != nil || page.NextPageToken == "" || ctx.Err() != nil {
			break
		}
		filter.PageToken = page.NextPageToken
	}
	f.sql = jobTexts(f.rows)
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
		meta := strings.Join([]string{row.User, row.Type, row.Statement, row.State, row.Ref.Project, row.Ref.Location, row.Error}, " ")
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
	cut, err := s.reader.WalkRuns(out.ctx, m.sql(), m.metadata(), func(r store.PickerRun) bool {
		ref := bq.JobRef{Project: r.Project, Location: r.Location, JobID: r.JobID}
		sql := r.SQL
		if s.loadedJobText(ref) != "" {
			// This listing already supplies the full body for the same job.
			sql = ""
		}
		short = short || possibleRunPrefix(sql)
		row := app.JobRow{Ref: ref, State: r.State, Type: "QUERY", SQL: sql, Error: r.Error, Created: r.Taken}
		if r.Elapsed > 0 {
			row.Ended = r.Taken.Add(r.Elapsed)
		}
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
