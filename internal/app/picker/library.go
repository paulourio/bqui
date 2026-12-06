package picker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

type fileName struct {
	store.Query
	fileID string
}

func queryHit(q fileName) Hit {
	return Hit{Key: Key{Source: Queries, Name: q.Path, FileID: q.fileID}, FileID: q.fileID, Path: q.Path, Title: q.Name, Detail: "Query · " + q.Workbook}
}

// Capture name-only locators after ranking, on the coordinator. This costs at
// most one stat per visible row while it stays in the heap.
func (r *ranked) captureQueryVersions() {
	for i := range r.hits {
		h := &r.hits[i]
		if h.Key.Source == Queries && h.FileID == "" && h.queryVersion == nil {
			info, err := os.Stat(h.Path)
			if err == nil && info.Mode().IsRegular() {
				h.queryVersion = info
			}
		}
	}
}

func nameScore(m matcher, title, qualified string) int {
	s := m.nameScore(title)
	if qualified != "" && qualified != title {
		s = max(s, m.nameScore(qualified))
	}
	return s
}

func (m matcher) names() bool    { return m.Mode == All || m.Mode == Names }
func (m matcher) sql() bool      { return m.Prompt != "" && (m.Mode == All || m.Mode == SQL) }
func (m matcher) metadata() bool { return m.Prompt != "" && (m.Mode == All || m.Mode == Metadata) }
func (s *Session) searchFiles(ctx context.Context, m matcher, out *sendHits) error {
	w := s.opts.Workspace
	if w == nil || w.Library() == nil {
		return nil
	}
	queries := m.Sources&Queries != 0
	snapshots := m.Sources&Snapshots != 0 && s.reader != nil && w.SnapshotKeepCount() > 0
	if !queries && !snapshots {
		return nil
	}
	if queries {
		s.searchEditor(m, out)
	}
	if err := s.discoverFiles(ctx, m, out); err != nil {
		return err
	}
	if queries && (m.sql() || m.metadata()) {
		if err := s.searchQueries(ctx, m, out); err != nil {
			return err
		}
	}
	if s.filesCut {
		out.flush("Library listing is partial")
	}
	if !snapshots {
		return nil
	}
	if !s.idsReady {
		anyRows, err := s.reader.HasSnapshots(ctx)
		if err != nil || !anyRows {
			return err
		}
		if err := s.loadQueryIDs(ctx); err != nil {
			return err
		}
	}
	return s.searchSnapshots(ctx, m, out)
}

func (s *Session) searchEditor(m matcher, out *sendHits) {
	w := s.opts.Workspace
	tab, id := w.PickerTab()
	q, ok := w.Library().Find(tab.File)
	if !ok || strings.HasPrefix(q.Workbook, ".") || strings.HasPrefix(q.Name, ".") {
		return
	}
	h := queryHit(fileName{Query: q, fileID: id})
	if m.names() {
		out.name(m, h, q.Workbook+"/"+q.Name)
	}
	if m.sql() {
		out.content(m, h, SQLField, tab.SQL)
	}
}

type filePage struct {
	rows          []fileName
	done, partial bool
	err           error
}

func (s *Session) listFiles() {
	var rows []fileName
	tab, currentID := s.opts.Workspace.PickerTab()
	flush := func(done, partial bool, err error) {
		select {
		case s.filePages <- filePage{rows, done, partial, err}:
		case <-s.ctx.Done():
		}
		rows = nil
	}
	first := true
	cut, err := s.opts.Workspace.Library().WalkPickerQueries(s.ctx, func(q store.Query) {
		f := fileName{Query: q}
		if q.Path == tab.File {
			f.fileID = currentID
		}
		rows = append(rows, f)
		if first || len(rows) == 64 {
			flush(false, false, nil)
			first = false
		}
	})
	flush(true, cut, err)
}

// Discovery belongs to the opening. A new request resumes consuming the
// same stream and can immediately search the prefix already discovered.
func (s *Session) discoverFiles(ctx context.Context, m matcher, out *sendHits) error {
	if s.filePages == nil {
		s.filePages = make(chan filePage, 2)
		s.tasks.Go(s.listFiles)
	}
	for i := 0; ; {
		if m.names() && m.Sources&Queries != 0 {
			if err := s.matchFileNames(ctx, m, out, i); err != nil {
				return err
			}
			i = len(s.files)
		}
		if s.filesReady {
			return s.fileErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case page := <-s.filePages:
			s.files = append(s.files, page.rows...)
			s.filesReady, s.filesCut, s.fileErr = page.done, page.partial, page.err
		}
	}
}

func (s *Session) matchFileNames(ctx context.Context, m matcher, out *sendHits, i int) error {
	s.names.begin(m.Request, len(s.files))
	for ; i < len(s.files); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.names.skip(i) {
			continue
		}
		q := s.files[i]
		score := nameScore(m, q.Name, q.Workbook+"/"+q.Name)
		if score == 0 {
			s.names.reject(i)
			continue
		}

		h := queryHit(q)
		h.Score = score
		out.add(h)
	}
	return nil
}

func (e *sendHits) name(m matcher, h Hit, qual string) {
	h.Score = nameScore(m, h.Title, qual)
	if h.Score > 0 {
		e.add(h)
	}
}

func (e *sendHits) content(m matcher, h Hit, field Field, text string) {
	h.Field = field
	if v, ok := m.contentMatch(e.ctx, text, h); ok {
		e.add(v)
	}
}

func (s *Session) searchQueries(ctx context.Context, m matcher, out *sendHits) error {
	current, id := s.opts.Workspace.PickerTab()
	remaining := store.DefaultFindLimits.MaxBytes
	var cut bool
	for _, q := range s.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		isOpen := current.File == q.Path
		if isOpen {
			q.fileID = id
		}
		h := queryHit(q)
		if m.metadata() {
			out.content(m, h, MetadataField, "workbook  "+q.Workbook)
		}
		if !m.metadata() && isOpen {
			continue
		}
		if remaining <= 0 {
			cut = true
			continue
		}
		headersOnly := !m.sql() || isOpen
		doc, used, err := store.ReadPickerDocument(ctx, q.Path, remaining, headersOnly)
		remaining -= used
		if errors.Is(err, fsbound.ErrTooLarge) {
			cut = true
			remaining = 0
			continue
		}
		if err != nil {
			out.flush("Some queries could not be read")
			continue
		}
		out.queryDocument(m, h, doc, used, isOpen)
	}
	if cut {
		out.flush("Query scan reached its byte limit")
	}
	return nil
}

// queryDocument matches metadata and body locations from the same descriptor.
func (e *sendHits) queryDocument(m matcher, h Hit, doc store.PickerDocument, used int64, isOpen bool) {
	if isOpen && doc.Query.ID != "" && doc.Query.ID != h.FileID {
		e.flush("An open query's header has changed")
		return
	}
	if !isOpen {
		h.queryVersion = doc.Version
		h.FileID = doc.Query.ID
	}
	if m.metadata() {
		e.content(m, h, MetadataField, queryMetadata(doc.Query))
	}
	if m.sql() && !isOpen {
		h.headerBytes = int(used) - len(doc.SQL)
		e.content(m, h, SQLField, doc.SQL)
	}
}

func queryMetadata(q store.SavedQuery) string {
	fields := []string{"title  " + q.Title}
	if q.Project != "" {
		fields = append(fields, "project  "+q.Project)
	}
	if q.DefaultDataset != "" {
		fields = append(fields, "default_dataset  "+q.DefaultDataset)
	}
	for _, k := range slices.Sorted(maps.Keys(q.Labels)) {
		fields = append(fields, "labels."+k+"  "+q.Labels[k])
	}
	return strings.Join(fields, "\n")
}

func (s *Session) loadQueryIDs(ctx context.Context) error {
	if s.ids == nil {
		s.ids = make(map[string]int)
	}
	current, id := s.opts.Workspace.PickerTab()
	for ; s.idsCursor < len(s.files); s.idsCursor++ {
		q := s.files[s.idsCursor]
		if err := ctx.Err(); err != nil {
			return err
		}
		if q.Path == current.File && id != "" {
			s.ids[id] = s.idsCursor
			continue
		}
		doc, used, err := store.ReadPickerDocument(ctx, q.Path, store.DefaultFindLimits.MaxBytes-s.idsBytes, true)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.idsBytes += used
		if err != nil {
			s.idsCut = true
			if errors.Is(err, fsbound.ErrTooLarge) {
				break
			}
			continue
		}
		if id := doc.Query.ID; id != "" {
			s.ids[id] = s.idsCursor
		}
	}
	s.idsReady = true
	return nil
}

func (s *Session) searchSnapshots(ctx context.Context, m matcher, out *sendHits) error {
	var readErr error
	var readBytes int64
	keep := s.opts.Workspace.SnapshotKeepCount()
	counts := make(map[string]int)
	cut, err := s.reader.Walk(ctx, true, false, func(row store.PickerRecord) bool {
		i, ok := s.ids[row.FileID]
		if !ok || counts[row.FileID] >= keep {
			return true
		}
		counts[row.FileID]++
		q := s.files[i]
		label := row.Taken.Local().Format("2006-01-02 15:04")
		h := Hit{Key: Key{Source: Snapshots, Name: row.FileID, ID: row.ID}, FileID: row.FileID, Path: q.Path, Title: q.Name, Detail: fmt.Sprintf("Snapshot · %s · %s", q.Workbook, label)}
		if m.names() {
			out.name(m, h, "")
		}
		if m.metadata() {
			out.content(m, h, MetadataField, strings.Join([]string{q.Workbook, row.State, label}, " "))
		}
		if !m.sql() {
			return true
		}
		body, e := s.reader.SnapshotText(ctx, row.FileID, row.ID, keep)
		if errors.Is(e, store.ErrSnapshotGone) {
			return true
		}
		if e != nil {
			readErr = e
			return false
		}
		readBytes += int64(len(body))
		if readBytes > store.DefaultFindLimits.MaxBytes {
			return false
		}
		out.content(m, h, SQLField, body)
		return true
	})
	if readErr != nil {
		return readErr
	}
	if cut || s.filesCut || s.idsCut {
		out.flush("Snapshot coverage is partial")
	}
	return err
}
