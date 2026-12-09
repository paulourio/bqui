package picker

import (
	"context"
	"fmt"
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

func (s *Session) fetchJobs() {
	defer close(s.jobs.remoteDone)
	if s.opts.Jobs == nil || s.opts.Filter.Project == "" {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	filter := s.opts.Filter
	filter.Limit = app.HistoryPage
	page, err := s.opts.Jobs.ListJobs(ctx, filter)
	s.jobs.remoteErr = err
	if page == nil {
		return
	}
	s.jobs.remotePartial = page.NextPageToken != "" || len(page.Jobs) > app.HistoryPage
	for _, job := range page.Jobs[:min(len(page.Jobs), app.HistoryPage)] {
		s.jobs.remote = append(s.jobs.remote, app.JobRowFromList(job))
	}
	s.jobs.remoteSQL = jobTexts(s.jobs.remote)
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
		searchJob(m, app.JobRow{Ref: ref, State: r.State, Type: "QUERY", SQL: sql, Error: r.Error}, r.ID, out)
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

func (s *Session) searchJobs(ctx context.Context, m *matcher, out *sendHits) error {
	s.jobs.remoteOnce.Do(func() { s.tasks.Go(s.fetchJobs) })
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
	case <-s.jobs.remoteDone:
	}
	if s.jobs.remotePartial {
		out.flush("Remote History coverage is partial")
	}
	if err := s.searchJobPage(m, s.jobs.remote, out); err != nil {
		return err
	}
	return s.jobs.remoteErr
}
