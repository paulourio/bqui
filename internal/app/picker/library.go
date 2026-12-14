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
	qualified string
	// labels are the file's header labels, read once when a search's l:
	// needs them (labelsRead).
	labels     map[string]string
	labelsRead bool
}

// queryRow is a listed saved query as the file qualifiers read it, its
// header labels read first when they are needed.
func (s *Session) queryRow(m *matcher, q *fileName) fileRow {
	if m.g.needsLabels() {
		s.readLabels(q)
	}
	return fileRow{q: *q, labels: q.labels, modified: q.Modified}
}

// editorFile is the open tab's file, kept for the session so its labels are
// read once, as a listed file's are.
func (s *Session) editorFile(q store.Query) *fileName {
	lib := &s.library
	if lib.editor == nil || lib.editor.Path != q.Path {
		f := makeFileName(q)
		lib.editor = &f
		return lib.editor
	}
	// A rename keeps the path; the title and names follow the file.
	labels, read := lib.editor.labels, lib.editor.labelsRead
	*lib.editor = makeFileName(q)
	lib.editor.labels, lib.editor.labelsRead = labels, read
	return lib.editor
}

// readLabels reads q's header labels once, within the library scan's byte
// budget; past it the file has none and the search says coverage is
// partial.
func (s *Session) readLabels(q *fileName) {
	if q.labelsRead {
		return
	}
	q.labelsRead = true
	lib := &s.library
	left := store.DefaultFindLimits.MaxBytes - lib.labelBytes
	if left <= 0 {
		lib.labelsCut = true
		return
	}
	meta, _, used, err := store.ReadPickerQuery(q.Path, left, true)
	lib.labelBytes += used
	if err == nil {
		q.labels = meta.Labels
	}
}

func makeFileName(q store.Query) fileName {
	qual := q.Name
	if q.Workbook != "" {
		qual = q.Workbook + "/" + q.Name
	}
	return fileName{Query: q, qualified: qual}
}

func queryHit(q fileName) Hit {
	detail := "Query"
	if q.Workbook != "" {
		detail = "Query · " + q.Workbook
	}
	return Hit{Key: Key{Source: Queries, Name: q.Path}, Path: q.Path, Title: q.DisplayTitle(), Place: q.Workbook, Detail: detail}
}

func queryNameScore(m *matcher, q fileName) int {
	title := q.DisplayTitle()
	s := nameScore(m, title, q.qualified)
	if q.Name != title {
		s = max(s, m.nameScore(q.Name))
	}
	if q.Workbook != "" && q.Name != title {
		s = max(s, m.nameScore(q.Workbook+"/"+title))
	}
	return s
}

func nameScore(m *matcher, title, qualified string) int {
	s := m.nameScore(title)
	if qualified != "" && qualified != title {
		s = max(s, m.nameScore(qualified))
	}
	return s
}

func (m *matcher) names() bool { return m.Mode == All || m.Mode == Names }
func (m *matcher) sql() bool {
	return m.Prompt != "" && !m.g.noSQL && (m.Mode == All || m.Mode == SQL)
}
func (m *matcher) metadata() bool { return m.Prompt != "" && (m.Mode == All || m.Mode == Metadata) }

func (s *Session) searchFiles(ctx context.Context, m *matcher, out *sendHits) error {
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
	if s.library.filesCut {
		out.flush("Library listing is partial")
	}
	s.flushLabelsNote(m, out)
	if !snapshots {
		return nil
	}
	if !s.library.idsReady {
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

func (s *Session) searchEditor(m *matcher, out *sendHits) {
	w := s.opts.Workspace
	tab, id := w.PickerTab()
	q, ok := w.Library().Find(tab.File)
	if !ok || strings.HasPrefix(q.Workbook, ".") || strings.HasPrefix(q.Name, ".") {
		return
	}
	f := s.editorFile(q)
	row := fileRow{q: *f}
	if m.g.needsLabels() {
		s.readLabels(f)
		row.labels = f.labels
	}
	// Unsaved edits are a change made now; else the file's time counts.
	if w.Unsaved() {
		row.modified = m.g.now
	} else if info, err := os.Stat(tab.File); err == nil {
		row.modified = info.ModTime()
	}
	if m.names() && m.g.keepQuery(&row, "") {
		if score := queryNameScore(m, row.q); score > 0 {
			h := queryHit(row.q)
			h.FileID = id
			h.Score = score
			out.add(h)
		}
	}
	if m.sql() && m.g.keepQuery(&row, tab.SQL) {
		if span, ok := m.locateLines(out.ctx, tab.SQL); ok {
			h := queryHit(row.q)
			h.FileID = id
			h.Field = SQLField
			out.add(fillMatchedLine(tab.SQL, h, span))
		}
	}
}

type filePage struct {
	rows          []fileName
	done, partial bool
	err           error
}

func (s *Session) listFiles() {
	var rows []fileName
	flush := func(done, partial bool, err error) {
		select {
		case s.library.filePages <- filePage{rows, done, partial, err}:
		case <-s.ctx.Done():
		}
		rows = nil
	}
	first := true
	cut, err := s.opts.Workspace.Library().WalkPickerQueries(s.ctx, func(q store.Query) {
		rows = append(rows, makeFileName(q))
		if first || len(rows) == 64 {
			flush(false, false, nil)
			first = false
		}
	})
	flush(true, cut, err)
}

// Discovery belongs to the opening. A new request resumes consuming the
// same stream and can immediately search the prefix already discovered.
func (s *Session) discoverFiles(ctx context.Context, m *matcher, out *sendHits) error {
	lib := &s.library
	if lib.filePages == nil {
		lib.filePages = make(chan filePage, 2)
		s.tasks.Go(s.listFiles)
	}
	for i := 0; ; {
		if m.names() && m.Sources&Queries != 0 {
			if err := s.matchFileNames(ctx, m, out, i); err != nil {
				return err
			}
			i = len(lib.files)
		}
		if lib.filesReady {
			return lib.fileErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case page := <-lib.filePages:
			lib.files = append(lib.files, page.rows...)
			lib.filesReady, lib.filesCut, lib.fileErr = page.done, page.partial, page.err
		}
	}
}

func (s *Session) matchFileNames(ctx context.Context, m *matcher, out *sendHits, i int) error {
	current, _ := s.opts.Workspace.PickerTab()
	files := s.library.files
	for ; i < len(files); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		q := &files[i]
		if q.Path == current.File {
			continue
		}
		if row := s.queryRow(m, q); !m.g.keepQuery(&row, "") {
			continue
		}
		score := queryNameScore(m, *q)
		if score == 0 {
			continue
		}
		h := queryHit(*q)
		h.Score = score
		out.add(h)
	}
	return nil
}

func (s *Session) searchQueries(ctx context.Context, m *matcher, out *sendHits) error {
	current, id := s.opts.Workspace.PickerTab()
	remaining := store.DefaultFindLimits.MaxBytes
	var cut bool
	for i := range s.library.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		q := s.library.files[i]
		isOpen := current.File == q.Path
		if !m.metadata() && isOpen {
			continue
		}
		if remaining <= 0 {
			cut = true
			break
		}
		if stop := searchQueryFile(ctx, m, out, q, isOpen, id, &remaining); stop {
			cut = true
			break
		}
	}
	if cut {
		out.flush("Query scan reached its byte limit")
	}
	return nil
}

// flushLabelsNote says, while l: is searched, when saved queries' labels
// were left unread.
func (s *Session) flushLabelsNote(m *matcher, out *sendHits) {
	if m.g.needsLabels() && s.library.labelsCut {
		out.flush("Query label coverage is partial")
	}
}

func searchQueryFile(ctx context.Context, m *matcher, out *sendHits, q fileName, isOpen bool, openID string, remaining *int64) bool {
	headersOnly := !m.sql() || isOpen
	meta, sql, used, err := store.ReadPickerQuery(q.Path, *remaining, headersOnly)
	*remaining -= used
	if err != nil {
		if errors.Is(err, fsbound.ErrTooLarge) && *remaining+used <= int64(store.MaxQueryBytes) {
			return true
		}
		out.flush("Some queries could not be read")
		return false
	}
	if isOpen && meta.ID != "" && meta.ID != openID {
		out.flush("An open query's header has changed")
		return false
	}
	fileID := meta.ID
	if isOpen {
		fileID = openID
	}
	emitQueryMatches(ctx, m, out, q, fileID, meta, sql, isOpen)
	return false
}

func emitQueryMatches(ctx context.Context, m *matcher, out *sendHits, q fileName, fileID string, meta store.SavedQuery, sql string, isOpen bool) {
	row := fileRow{q: q, labels: meta.Labels, modified: q.Modified}
	if m.metadata() && m.g.keepQuery(&row, "") {
		metaCopy := meta
		metaCopy.Title = metadataTitle(q, meta)
		body := queryMetadata(q.Workbook, metaCopy)
		if span, ok := m.locateLines(ctx, body); ok {
			h := queryHit(q)
			h.FileID = fileID
			h.Field = MetadataField
			out.add(fillMatchedLine(body, h, span))
		}
	}
	if m.sql() && !isOpen && m.g.keepQuery(&row, sql) {
		if span, ok := m.locateLines(ctx, sql); ok {
			h := queryHit(q)
			h.FileID = fileID
			h.Field = SQLField
			out.add(fillMatchedLine(sql, h, span))
		}
	}
}

// metadataTitle is the title a listed query's metadata shows: its custom
// title, else its header's title, else the name the library gives it.
// ReadPickerQuery defaults a missing header title by filepath.Ext, which
// for a multi-dot extension (a.bq.sql under [".bq.sql"]) is not the
// library's name ("a.bq", not "a").
func metadataTitle(q fileName, meta store.SavedQuery) string {
	switch {
	case q.Title != "":
		return q.Title
	case meta.Title == store.DefaultQueryTitle(q.Path):
		return q.Name
	default:
		return meta.Title
	}
}

func queryMetadata(workbook string, q store.SavedQuery) string {
	fields := []string{"workbook  " + workbook}
	if q.Title != "" {
		fields = append(fields, "title  "+q.Title)
	}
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
	lib := &s.library
	if lib.ids == nil {
		lib.ids = make(map[string]int)
	}
	current, id := s.opts.Workspace.PickerTab()
	var missingPaths []string
	missingIdx := make(map[string]int)
	for ; lib.idsCursor < len(lib.files); lib.idsCursor++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		q := lib.files[lib.idsCursor]
		qid, stop, err := s.scanQueryHeaderID(ctx, q, current.File, id)
		if err != nil {
			return err
		}
		if stop {
			break
		}
		if qid != "" {
			lib.ids[qid] = lib.idsCursor
		} else {
			missingPaths = append(missingPaths, q.Path)
			missingIdx[q.Path] = lib.idsCursor
		}
	}
	s.fillSQLiteQueryIDs(ctx, missingPaths, missingIdx)
	lib.idsReady = true
	return nil
}

func (s *Session) scanQueryHeaderID(ctx context.Context, q fileName, currentFile, currentID string) (qid string, stop bool, err error) {
	if q.Path == currentFile && currentID != "" {
		return currentID, false, nil
	}
	if sid := s.opts.Workspace.Sidecars().IDOf(q.Path); sid != "" {
		return sid, false, nil
	}
	lib := &s.library
	meta, _, used, rerr := store.ReadPickerQuery(q.Path, store.DefaultFindLimits.MaxBytes-lib.idsBytes, true)
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	lib.idsBytes += used
	if rerr != nil {
		lib.idsCut = true
		return "", errors.Is(rerr, fsbound.ErrTooLarge), nil
	}
	return meta.ID, false, nil
}

func (s *Session) fillSQLiteQueryIDs(ctx context.Context, missingPaths []string, missingIdx map[string]int) {
	if len(missingPaths) == 0 || s.reader == nil {
		return
	}
	mapped, err := s.reader.LookupFileIdentities(ctx, missingPaths)
	if err != nil {
		return
	}
	for p, fid := range mapped {
		if idx, ok := missingIdx[p]; ok && fid != "" {
			if _, exists := s.library.ids[fid]; !exists {
				s.library.ids[fid] = idx
			}
		}
	}
}

func (s *Session) searchSnapshots(ctx context.Context, m *matcher, out *sendHits) error {
	var readErr error
	var readBytes int64
	var bytesCut bool
	keep := s.opts.Workspace.SnapshotKeepCount()
	counts := make(map[string]int)
	cut, err := s.reader.WalkSnapshots(ctx, func(row store.PickerSnapshot) bool {
		i, ok := s.library.ids[row.FileID]
		if !ok || counts[row.FileID] >= keep {
			return true
		}
		counts[row.FileID]++
		q := s.library.files[i]
		snap := fileRow{q: q, created: row.Taken, modified: row.Taken}
		if !m.g.keepFile(&snap) {
			return true
		}
		if m.g.keepQuery(&snap, "") {
			emitSnapshotHead(m, out, q, row)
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
		if readBytes > store.DefaultSnapshotLimits.TotalBytes {
			bytesCut = true
			return false
		}
		emitSnapshotBody(m, out, q, row, body)
		return true
	})
	if readErr != nil {
		return readErr
	}
	if cut || bytesCut || s.library.filesCut || s.library.idsCut {
		out.flush("Snapshot coverage is partial")
	}
	return err
}

// emitSnapshotBody adds the SQL hit of a snapshot's body, if the search
// and the q: terms match it.
func emitSnapshotBody(m *matcher, out *sendHits, q fileName, row store.PickerSnapshot, body string) {
	snap := fileRow{q: q, created: row.Taken, modified: row.Taken}
	if !m.g.keepQuery(&snap, body) {
		return
	}
	if span, ok := m.locateLines(out.ctx, body); ok {
		h := snapshotHit(q, row, row.Taken.Local().Format("2006-01-02 15:04"))
		h.Field = SQLField
		out.add(fillMatchedLine(body, h, span))
	}
}

func snapshotHit(q fileName, row store.PickerSnapshot, label string) Hit {
	detail := "Snapshot · " + label
	if q.Workbook != "" {
		detail = fmt.Sprintf("Snapshot · %s · %s", q.Workbook, label)
	}
	return Hit{Key: Key{Source: Snapshots, Name: row.FileID, ID: row.ID}, FileID: row.FileID, Path: q.Path, Title: q.DisplayTitle(), Place: q.Workbook, Detail: detail}
}

func emitSnapshotHead(m *matcher, out *sendHits, q fileName, row store.PickerSnapshot) {
	var label string
	if m.names() {
		if score := max(nameScore(m, q.DisplayTitle(), ""), nameScore(m, q.Name, "")); score > 0 {
			label = row.Taken.Local().Format("2006-01-02 15:04")
			h := snapshotHit(q, row, label)
			h.Score = score
			out.add(h)
		}
	}
	if m.metadata() {
		if label == "" {
			label = row.Taken.Local().Format("2006-01-02 15:04")
		}
		meta := strings.Join([]string{q.Workbook, row.Source, label}, " ")
		if span, ok := m.locateLines(out.ctx, meta); ok {
			h := snapshotHit(q, row, label)
			h.Field = MetadataField
			out.add(fillMatchedLine(meta, h, span))
		}
	}
}
