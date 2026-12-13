package picker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

const previewBytes = 8 << 10

// OpenKind selects the action triggered when activating a picker hit.
type OpenKind uint8

// Supported OpenKind values.
const (
	OpenQuery OpenKind = iota
	OpenInspectCatalog
	OpenJob
	OpenJobSQL
	OpenInspectJob
	OpenSnapshot
)

// Reference returns the catalog object Insert Reference (⌘I) puts in the
// editor for h, and false when h names none: queries, jobs, snapshots, and
// the catalog objects Edit ▸ Insert Reference skips (app.ObjectInfo.CanInsert).
func (h Hit) Reference() (app.ObjectInfo, bool) {
	if h.Key.Source != Catalog {
		return app.ObjectInfo{}, false
	}
	info, ok := app.CatalogObject(h.Object)
	if !ok || !info.CanInsert() {
		return app.ObjectInfo{}, false
	}
	return info, true
}

// OpenAction holds the resolved payload for activating a picker hit.
type OpenAction struct {
	Kind   OpenKind
	Path   string
	Line   int
	Column int
	Title  string
	Text   string
	Job    bq.JobRef
	Object catalog.SearchHit
}

// ResolveOpen resolves the activation payload for a selected hit off the UI thread.
func (s *Session) ResolveOpen(ctx context.Context, h Hit) (OpenAction, error) {
	if !s.beginRead(ctx) {
		return OpenAction{}, s.readErr(ctx)
	}
	defer s.endRead()

	switch h.Key.Source {
	case Catalog:
		return OpenAction{Kind: OpenInspectCatalog, Object: h.Object}, nil
	case Queries:
		if h.Path == "" {
			return OpenAction{}, errors.New("missing query path")
		}
		var line, col int
		if h.Field == SQLField && h.Line > 0 {
			line, col = h.Line, h.Column
		}
		return OpenAction{Kind: OpenQuery, Path: h.Path, Line: line, Column: col}, nil
	case Snapshots:
		text, err := s.snapshotText(ctx, h)
		if err != nil {
			return OpenAction{}, err
		}
		return OpenAction{Kind: OpenSnapshot, Title: h.Title + " snapshot", Text: text}, nil
	case Jobs:
		text, err := s.jobText(ctx, h)
		if err != nil {
			return OpenAction{}, err
		}
		switch {
		case h.Key.Name == "":
			return OpenAction{Kind: OpenJobSQL, Title: h.Title, Text: text}, nil
		case strings.TrimSpace(text) == "" || (h.JobType != "" && h.JobType != "QUERY"):
			return OpenAction{Kind: OpenInspectJob, Job: h.Key.Job()}, nil
		default:
			return OpenAction{Kind: OpenJob, Job: h.Key.Job(), Text: text}, nil
		}
	default:
		return OpenAction{}, nil
	}
}

// Text resolves full SQL on activation. No full text is kept in a Hit.
func (s *Session) Text(ctx context.Context, h Hit) (string, error) {
	if !s.beginRead(ctx) {
		return "", s.readErr(ctx)
	}
	defer s.endRead()

	switch h.Key.Source {
	case Queries:
		return s.queryText(h)
	case Snapshots:
		return s.snapshotText(ctx, h)
	case Jobs:
		return s.jobText(ctx, h)
	default:
		return "", nil
	}
}

func (s *Session) queryText(h Hit) (string, error) {
	if s.opts.Workspace != nil {
		tab, _ := s.opts.Workspace.PickerTab()
		if h.Path == tab.File {
			return tab.SQL, nil
		}
	}
	_, sqlText, err := store.ReadQuery(h.Path)
	return sqlText, err
}

func (s *Session) snapshotText(ctx context.Context, h Hit) (string, error) {
	if err := s.validateSnapshot(ctx, h); err != nil {
		return "", err
	}
	return s.reader.SnapshotText(ctx, h.FileID, h.Key.ID, s.opts.Workspace.SnapshotKeepCount())
}

func (s *Session) jobText(ctx context.Context, h Hit) (string, error) {
	ref := h.Key.Job()
	if ref.JobID != "" && h.JobType != "" && h.JobType != "QUERY" {
		return "", nil
	}
	if ref.JobID != "" {
		text, done, err := s.remoteOrLocalJobText(ctx, h, ref)
		if done || err != nil {
			return text, err
		}
	}
	id, err := s.jobRunID(ctx, h)
	if err != nil || id == 0 {
		return "", err
	}
	text, err := s.reader.RunText(ctx, id)
	if err == nil && ref.JobID == "" {
		return app.CheckQuerySQL(text)
	}
	return text, err
}

func (s *Session) remoteOrLocalJobText(ctx context.Context, h Hit, ref bq.JobRef) (string, bool, error) {
	if text := s.loadedJobText(ref); text != "" {
		return text, true, nil
	}
	if h.RunID != 0 && s.reader != nil {
		text, err := s.reader.RunText(ctx, h.RunID)
		if err == nil && !possibleRunPrefix(text) {
			return text, true, nil
		}
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
	}
	// Wait for the current remote fetch when full SQL is not already
	// available locally.
	fetches := s.fetches()
	if len(fetches) == 0 {
		return "", false, nil
	}
	select {
	case <-ctx.Done():
		return "", false, ctx.Err()
	case <-s.ctx.Done():
		return "", false, s.ctx.Err()
	case <-fetches[0].done:
	}
	if text := s.loadedJobText(ref); text != "" {
		return text, true, nil
	}
	return "", false, nil
}

// A result can match only History metadata such as the user. Its SQL may be
// in a local row that did not match the prompt and never reached the heap.
func (s *Session) jobRunID(ctx context.Context, h Hit) (int64, error) {
	if s.reader == nil {
		return 0, nil
	}
	if h.RunID != 0 || h.Key.Name == "" {
		return h.RunID, nil
	}
	ref := h.Key.Job()
	return s.reader.JobRunID(ctx, ref.Project, ref.Location, ref.JobID)
}

func (s *Session) loadedJobText(ref bq.JobRef) string {
	if ref.JobID == "" {
		return ""
	}
	if text := s.jobs.loadedSQL[ref]; text != "" {
		return text
	}
	for _, f := range s.fetches() {
		select {
		case <-f.done:
			if text := f.sql[ref]; text != "" {
				return text
			}
		default:
		}
	}
	return ""
}

// Preview reads a bounded excerpt around a match.
func (s *Session) Preview(ctx context.Context, h Hit) (string, error) {
	if !s.beginRead(ctx) {
		return "", s.readErr(ctx)
	}
	defer s.endRead()

	if h.Key.Source == Catalog {
		if h.Key.Kind == catalog.SearchKindTable || h.Key.Kind == catalog.SearchKindShardGroup {
			return s.tablePreview(ctx, h)
		}
		return previewSummary(h.Object.FriendlyName, h.Detail), nil
	}
	switch h.Key.Source {
	case Queries:
		return s.queryPreview(ctx, h)
	case Snapshots:
		return s.snapshotPreview(ctx, h)
	case Jobs:
		return s.jobPreview(ctx, h)
	default:
		return "", nil
	}
}

func (s *Session) snapshotPreview(ctx context.Context, h Hit) (string, error) {
	if err := s.validateSnapshot(ctx, h); err != nil {
		return "", err
	}
	if h.Field == MetadataField {
		return h.Excerpt, nil
	}
	body, err := s.reader.SnapshotText(ctx, h.FileID, h.Key.ID, s.opts.Workspace.SnapshotKeepCount())
	if err != nil {
		return "", err
	}
	return previewMemory(ctx, body, h)
}

func (s *Session) jobPreview(ctx context.Context, h Hit) (string, error) {
	if h.Field == MetadataField {
		return h.Excerpt, nil
	}
	if text := s.loadedJobText(h.Key.Job()); text != "" {
		return previewMemory(ctx, text, h)
	}
	id, err := s.jobRunID(ctx, h)
	if err != nil || id == 0 {
		return "", err
	}
	body, err := s.reader.RunText(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("this run is no longer in History")
	}
	if err != nil {
		return "", err
	}
	return previewMemory(ctx, body, h)
}

func (s *Session) queryPreview(ctx context.Context, h Hit) (string, error) {
	if s.opts.Workspace != nil {
		tab, _ := s.opts.Workspace.PickerTab()
		if h.Path == tab.File {
			if h.Field == MetadataField {
				return h.Excerpt, nil
			}
			return previewMemory(ctx, tab.SQL, h)
		}
	}
	if h.Field == MetadataField {
		return h.Excerpt, nil
	}
	_, body, err := store.ReadQuery(h.Path)
	if err != nil {
		return "", err
	}
	return previewMemory(ctx, body, h)
}

// validateSnapshot checks that the file at h.Path still has the ID h's
// snapshot was taken under, resolved as the listing resolves it
// (scanQueryHeaderID, fillSQLiteQueryIDs): the open tab, the sidecars,
// the file's header, and for a file without one its recorded identity.
func (s *Session) validateSnapshot(ctx context.Context, h Hit) error {
	if s.reader == nil {
		return store.ErrSnapshotGone
	}
	tab, id := s.opts.Workspace.PickerTab()
	if h.Path == tab.File && h.FileID == id {
		return nil
	}
	if sid := s.opts.Workspace.Sidecars().IDOf(h.Path); sid != "" {
		return snapshotOf(sid, h)
	}
	meta, _, _, err := store.ReadPickerQuery(h.Path, store.MaxQueryBytes, true)
	if err != nil {
		return err
	}
	if meta.ID != "" {
		return snapshotOf(meta.ID, h)
	}
	mapped, err := s.reader.LookupFileIdentities(ctx, []string{h.Path})
	if err != nil {
		return err
	}
	return snapshotOf(mapped[h.Path], h)
}

// snapshotOf reports ErrSnapshotGone unless fileID is h's file.
func snapshotOf(fileID string, h Hit) error {
	if fileID == "" || fileID != h.FileID {
		return store.ErrSnapshotGone
	}
	return nil
}

func previewSummary(parts ...string) string {
	var b strings.Builder
	for _, part := range parts {
		if part == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		n := min(len(part), previewBytes-b.Len())
		for steps := 0; n > 0 && n < len(part) && !utf8.RuneStart(part[n]) && steps < utf8.UTFMax-1; steps++ {
			n--
		}
		b.WriteString(part[:n])
		if n != len(part) || b.Len() >= previewBytes-1 {
			break
		}
	}
	return b.String()
}

func previewMemory(ctx context.Context, body string, h Hit) (string, error) {
	if h.previewOffset > len(body) {
		return h.Excerpt, nil
	}
	start := h.previewOffset
	for steps := 0; start < len(body) && !utf8.RuneStart(body[start]) && steps < utf8.UTFMax-1; steps++ {
		start++
	}
	end := min(len(body), start+previewBytes)
	if end < len(body) {
		for steps := 0; end > start && !utf8.RuneStart(body[end]) && steps < utf8.UTFMax-1; steps++ {
			end--
		}
	}
	return previewLines(ctx, body[start:end], h)
}

func trimTrailingIncompleteRune(s string) string {
	n := len(s)
	limit := max(0, n-(utf8.UTFMax-1))
	for i := n - 1; i >= limit; i-- {
		if utf8.RuneStart(s[i]) {
			if !utf8.FullRuneInString(s[i:]) {
				return s[:i]
			}
			break
		}
	}
	return s
}

func previewLines(ctx context.Context, body string, h Hit) (string, error) {
	if len(body) >= previewBytes {
		body = trimTrailingIncompleteRune(body)
	}
	body = strings.ToValidUTF8(body, "\ufffd")
	lineNumber := h.Line
	start := 1
	if lineNumber > 5 {
		start = lineNumber - 5
	}
	var b strings.Builder
	n := max(1, h.previewLine) - 1
	for line := range strings.SplitSeq(body, "\n") {
		n++
		if n < start {
			continue
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if n >= start+28 || b.Len() >= previewBytes {
			break
		}
		prefix := "  "
		if n == lineNumber {
			prefix = "› "
		}
		limit := min(len(line), previewBytes-b.Len())
		for steps := 0; limit > 0 && limit < len(line) && !utf8.RuneStart(line[limit]) && steps < utf8.UTFMax-1; steps++ {
			limit--
		}
		fmt.Fprintf(&b, "%s%4d  %s\n", prefix, n, line[:limit])
	}
	return b.String(), nil
}
