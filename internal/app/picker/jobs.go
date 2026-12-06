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
	defer close(s.remoteDone)
	if s.opts.Jobs == nil || s.opts.Filter.Project == "" {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	filter := s.opts.Filter
	filter.Limit = app.HistoryPage
	page, err := s.opts.Jobs.ListJobs(ctx, filter)
	s.remoteErr = err
	if page == nil {
		return
	}
	s.remotePartial = page.NextPageToken != "" || len(page.Jobs) > app.HistoryPage
	for _, job := range page.Jobs[:min(len(page.Jobs), app.HistoryPage)] {
		s.remote = append(s.remote, app.JobRowFromList(job))
	}
	s.remoteSQL = jobTexts(s.remote)
}

func searchJob(m matcher, row app.JobRow, runID int64, out *sendHits, emitSQL func(Hit)) {
	key := Key{Source: Jobs, Project: row.Ref.Project, Dataset: row.Ref.Location, Name: row.Ref.JobID}
	title := key.Name
	if title == "" {
		if runID == 0 {
			return
		}
		key.ID = runID
		title = fmt.Sprintf("Local run %d", runID)
	}
	h := Hit{Key: key, RunID: runID, Title: title, Detail: "Job · " + row.Ref.Project + " · " + row.State, JobType: row.Type}
	if m.names() {
		out.name(m, h, key.Project+"."+title)
	}
	if m.sql() && row.SQL != "" {
		h.Field = SQLField
		if v, ok := m.matchLines(out.ctx, row.SQL, h, runID != 0 && possibleRunPrefix(row.SQL)); ok {
			emitSQL(v)
		}
	}
	if m.metadata() {
		out.content(m, h, MetadataField, strings.Join([]string{row.User, row.Type, row.Statement, row.State, row.Ref.Project, row.Ref.Location, row.Error}, " "))
	}
}

// The retained runs schema predates F3. At the limit, trimming a partial
// UTF-8 rune can leave up to three unused bytes without recording a flag.
func possibleRunPrefix(text string) bool { return len(text) >= store.MaxRunTextBytes-(utf8.UTFMax-1) }

func (s *Session) searchJobPage(m matcher, rows []app.JobRow, out *sendHits) error {
	for _, row := range rows {
		if err := out.ctx.Err(); err != nil {
			return err
		}
		row.SQL = s.loadedJobText(row.Ref)
		searchJob(m, row, 0, out, out.add)
	}
	return nil
}

// SQLite stores a prefix of long job SQL. Keep the best matching local refs
// until the remote page arrives. Its 50 entries can supersede at most 50
// distinct local hits, so the remaining top 100 are still available.
func (s *Session) localJobHits(m matcher, out *sendHits) (ranked, error) {
	pending := ranked{index: make(map[Key]int)}
	if s.reader == nil {
		return pending, nil
	}
	emit := func(h Hit) {
		if h.Key.Name == "" || s.opts.Jobs == nil || s.opts.Filter.Project == "" {
			out.add(h)
			return
		}
		select {
		case <-s.remoteDone:
			if s.remoteSQL[h.Key.Job()] == "" {
				out.add(h)
			}
		default:
			pending.offerLimit(h, resultLimit+app.HistoryPage)
		}
	}
	short := false
	cut, err := s.reader.WalkRuns(out.ctx, m.sql(), m.metadata(), func(r store.PickerRecord) bool {
		ref := bq.JobRef{Project: r.Project, Location: r.Location, JobID: r.JobID}
		sql := r.SQL
		if s.loadedJobText(ref) != "" {
			// This listing already supplies the full body for the same job.
			sql = ""
		}
		short = short || possibleRunPrefix(sql)
		searchJob(m, app.JobRow{Ref: ref, State: r.State, Type: "QUERY", SQL: sql, Error: r.Error}, r.ID, out, emit)
		return true
	})
	if cut {
		out.flush("Local run coverage is partial")
	}
	if short {
		out.flush("Some local run SQL may be truncated")
	}
	return pending, err
}

func (s *Session) searchJobs(ctx context.Context, m matcher, out *sendHits) error {
	s.remoteOnce.Do(func() { s.tasks.Go(s.fetchJobs) })
	if err := s.searchJobPage(m, s.opts.Loaded, out); err != nil {
		return err
	}
	pending, err := s.localJobHits(m, out)
	if err != nil && ctx.Err() == nil {
		out.flush(err.Error())
	}
	out.flush("")
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.remoteDone:
	}
	for _, h := range pending.hits {
		if s.remoteSQL[h.Key.Job()] == "" {
			out.add(h)
		}
	}
	if s.remotePartial {
		out.flush("Remote History coverage is partial")
	}
	if err := s.searchJobPage(m, s.remote, out); err != nil {
		return err
	}
	return s.remoteErr
}
