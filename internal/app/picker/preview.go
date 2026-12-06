package picker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

const previewBytes = 8 << 10

// Text resolves full SQL on activation. The caller revalidates the selected
// generation before changing the document. No full text is kept in a Hit.
func (s *Session) Text(ctx context.Context, h Hit) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch h.Key.Source {
	case Queries:
		doc, err := s.ReadQuery(ctx, h)
		return doc.SQL, err
	case Snapshots:
		if err := s.validateSnapshot(ctx, h); err != nil {
			return "", err
		}
		return s.reader.SnapshotText(ctx, h.FileID, h.Key.ID, s.opts.Workspace.SnapshotKeepCount())
	case Jobs:
		return s.jobText(ctx, h)
	default:
		return "", nil
	}
}

// ReadQuery resolves a selected query off the UI thread. The caller applies the
// document only if its search generation and selection still own the action.
func (s *Session) ReadQuery(ctx context.Context, h Hit) (store.PickerDocument, error) {
	if err := ctx.Err(); err != nil {
		return store.PickerDocument{}, err
	}
	if h.FileID == "" && h.queryVersion == nil {
		return store.PickerDocument{}, store.ErrPickerQueryChanged
	}
	tab, id := s.opts.Workspace.PickerTab()
	if h.Path == tab.File {
		if h.FileID != "" && h.FileID != id {
			return store.PickerDocument{}, store.ErrPickerQueryChanged
		}
		if h.queryVersion != nil && h.FileID == "" {
			// A name hit discovered before this document was opened has only a
			// filesystem identity. Opening a legacy file can assign a new ID.
			info, err := os.Stat(h.Path)
			if err != nil || !store.SamePickerVersion(h.queryVersion, info) {
				return store.PickerDocument{}, store.ErrPickerQueryChanged
			}
		}
		return store.PickerDocument{Query: store.SavedQuery{Path: h.Path, ID: id}, SQL: tab.SQL}, nil
	}
	doc, _, err := store.ReadPickerDocument(ctx, h.Path, store.MaxQueryBytes, false)
	if err != nil {
		return store.PickerDocument{}, err
	}
	if h.FileID != "" && doc.Query.ID != h.FileID || h.queryVersion != nil && !store.SamePickerVersion(h.queryVersion, doc.Version) {
		return store.PickerDocument{}, store.ErrPickerQueryChanged
	}
	return doc, nil
}

func (s *Session) jobText(ctx context.Context, h Hit) (string, error) {
	ref := h.Key.Job()
	if ref.JobID != "" && h.JobType != "" && h.JobType != "QUERY" {
		return "", nil
	}
	if ref.JobID != "" {
		if text := s.loadedSQL[ref]; text != "" {
			return text, nil
		}
		// A visible job came from searchJobs, which has already started the
		// session's page fetch. Prefer its full text before opening a prefix.
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-s.ctx.Done():
			return "", s.ctx.Err()
		case <-s.remoteDone:
		}
		if text := s.remoteSQL[ref]; text != "" {
			return text, nil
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
	if text := s.loadedSQL[ref]; text != "" {
		return text
	}
	select {
	case <-s.remoteDone:
		return s.remoteSQL[ref]
	default:
		return ""
	}
}

// Preview reads a bounded excerpt around a match.
func (s *Session) Preview(ctx context.Context, h Hit) (string, error) {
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
	size := previewBytes
	if h.Field == MetadataField {
		size = 0
	}
	body, err := s.reader.SnapshotPreview(ctx, h.FileID, h.Key.ID, h.previewOffset, size, s.opts.Workspace.SnapshotKeepCount())
	if err != nil {
		return "", err
	}
	if h.Field == MetadataField {
		return h.Excerpt, nil
	}
	return previewLines(ctx, body, h)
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
	body, err := s.reader.RunPreview(ctx, id, h.previewOffset, previewBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("this run is no longer in History")
	}
	if err != nil {
		return "", err
	}
	return previewLines(ctx, body, h)
}

func (s *Session) queryPreview(ctx context.Context, h Hit) (string, error) {
	tab, id := s.opts.Workspace.PickerTab()
	if h.Path == tab.File {
		if h.FileID != id {
			return "", store.ErrPickerQueryChanged
		}
		if h.Field == MetadataField {
			return h.Excerpt, nil
		}
		return previewMemory(ctx, tab.SQL, h)
	}
	if h.FileID == "" && h.queryVersion == nil {
		return "", store.ErrPickerQueryChanged
	}
	if h.Field == MetadataField {
		info, err := os.Stat(h.Path)
		if err != nil {
			return "", err
		}
		if !store.SamePickerVersion(h.queryVersion, info) {
			return "", store.ErrPickerQueryChanged
		}
		return h.Excerpt, nil
	}
	body, err := store.PickerQueryPreview(ctx, h.Path, h.queryVersion, h.FileID, h.headerBytes, h.previewOffset, previewBytes, h.Field == SQLField)
	if err != nil {
		return "", err
	}
	return previewLines(ctx, body, h)
}

func (s *Session) validateSnapshot(ctx context.Context, h Hit) error {
	if s.reader == nil {
		return store.ErrSnapshotGone
	}
	tab, id := s.opts.Workspace.PickerTab()
	if h.Path == tab.File && h.FileID == id {
		return nil
	}
	doc, _, err := store.ReadPickerDocument(ctx, h.Path, store.MaxQueryBytes, true)
	if err != nil {
		return err
	}
	if doc.Query.ID != h.FileID {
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
		for n > 0 && n < len(part) && !utf8.RuneStart(part[n]) {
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
	end := min(len(body), h.previewOffset+previewBytes)
	return previewLines(ctx, body[h.previewOffset:end], h)
}

func previewLines(ctx context.Context, body string, h Hit) (string, error) {
	body = strings.ToValidUTF8(body, "�")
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
		for limit > 0 && limit < len(line) && !utf8.RuneStart(line[limit]) {
			limit--
		}
		fmt.Fprintf(&b, "%s%4d  %s\n", prefix, n, line[:limit])
	}
	return b.String(), nil
}
