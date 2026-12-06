package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/paulourio/bqui/internal/fsbound"
)

// PickerReader owns a read-only connection. Slow searches do not occupy the
// connection used by autosave. Each page releases its cursor before delivery.
type PickerReader struct{ db *sql.DB }

// OpenPickerReader opens the same database read-only on a separate connection.
func (d *DB) OpenPickerReader(ctx context.Context) (*PickerReader, error) {
	var seq int
	var name, path string
	if err := d.db.QueryRowContext(ctx, "PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		return nil, err
	}
	if path == "" {
		return nil, errors.New("picker requires a file-backed history database")
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &PickerReader{db: db}, nil
}

// Close releases the picker connection.
func (r *PickerReader) Close() error { return r.db.Close() }

// WalkPickerQueries streams names immediately. Header IDs are resolved only
// when needed for snapshots. Match the library tree, including regular-file
// symlinks but never linked directories, devices or pipes.
func (l *Library) WalkPickerQueries(ctx context.Context, visit func(Query)) (bool, error) {
	left := DefaultFindLimits.MaxEntries
	wbs, cut, err := fsbound.ReadDir(l.Root, left)
	if err != nil {
		return false, err
	}
	left -= len(wbs)
	for _, wb := range dirsOf(wbs) {
		if err = ctx.Err(); err != nil {
			return cut, err
		}
		if left <= 0 {
			return true, nil
		}
		dir := filepath.Join(l.Root, wb)
		entries, trunc, e := fsbound.ReadDir(dir, left)
		if e != nil {
			cut = true
			continue
		}
		cut = cut || trunc
		left -= len(entries)
		for _, f := range treeQueries(entries) {
			if err = ctx.Err(); err != nil {
				return cut, err
			}
			path := filepath.Join(dir, f.Name())
			if !pickerRegular(path, f) {
				continue
			}
			visit(Query{Name: f.Name()[:len(f.Name())-len(sqlExt)], Path: path, Workbook: wb})
		}
	}
	return cut, nil
}

func pickerRegular(path string, entry os.DirEntry) bool {
	if entry.Type()&os.ModeSymlink == 0 {
		return entry.Type().IsRegular()
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// HasSnapshots avoids reading library headers when there are no saved versions.
func (r *PickerReader) HasSnapshots(ctx context.Context) (bool, error) {
	var anyRows bool
	err := r.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM snapshots)").Scan(&anyRows)
	return anyRows, err
}

// PickerRecord is either a local run or a saved query version. Text is
// requested only by content scans; the lightweight inventory omits it.
type PickerRecord struct {
	ID                                                  int64
	FileID, Project, Location, JobID, State, SQL, Error string
	Taken                                               time.Time
}

// Walk pages through local runs or snapshots, newest first.
func (r *PickerReader) Walk(ctx context.Context, snapshots, withText bool, visit func(PickerRecord) bool) (bool, error) {
	return r.walkPicker(ctx, snapshots, withText, false, visit)
}

// WalkRuns pages through retained jobs, loading the requested bodies only.
func (r *PickerReader) WalkRuns(ctx context.Context, withSQL, withError bool, visit func(PickerRecord) bool) (bool, error) {
	return r.walkPicker(ctx, false, withSQL, withError, visit)
}

func (r *PickerReader) walkPicker(ctx context.Context, snapshots, withText, withError bool, visit func(PickerRecord) bool) (bool, error) {
	size := 128
	if withText || withError {
		size = 1
	}
	return r.walk(ctx, pickerQuery(snapshots, withText, withError), size, visit)
}

func pickerQuery(snapshots, withText, withError bool) string {
	columns := "id,file_id,project,location,job_id,state,started"
	table := "runs"
	if snapshots {
		columns = "id,file_id,'','','',source,taken"
		table = "snapshots"
	}
	body := "''"
	if withText {
		body = "sql"
		if snapshots {
			body = "text"
		}
	}
	errorColumn := "''"
	if withError {
		errorColumn = "error"
	}
	return "SELECT " + columns + "," + body + "," + errorColumn + " FROM " + table + " WHERE id < ? ORDER BY id DESC LIMIT ?"
}

func (r *PickerReader) walk(ctx context.Context, query string, size int, visit func(PickerRecord) bool) (bool, error) {
	cursor := int64(1<<63 - 1)
	total := 0
	for count := 0; count <= MaxStoredRuns; {
		page, err := r.page(ctx, query, cursor, size)
		if err != nil {
			return false, err
		}
		for _, row := range page {
			cursor = row.ID
			count++
			total += len(row.SQL) + len(row.Error)
			if count > MaxStoredRuns || int64(total) > DefaultFindLimits.MaxBytes {
				return true, nil
			}
			if err = ctx.Err(); err != nil {
				return false, err
			}
			if !visit(row) {
				return true, nil
			}
		}
		if len(page) < size {
			return false, nil
		}
	}
	return true, nil
}

func (r *PickerReader) page(ctx context.Context, q string, cursor int64, size int) ([]PickerRecord, error) {
	rows, err := r.db.QueryContext(ctx, q, cursor, size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var page []PickerRecord
	for rows.Next() {
		var item PickerRecord
		var stamp int64
		if err = rows.Scan(&item.ID, &item.FileID, &item.Project, &item.Location, &item.JobID, &item.State, &stamp, &item.SQL, &item.Error); err != nil {
			return nil, err
		}
		item.Taken = time.UnixMilli(stamp)
		page = append(page, item)
	}
	return page, rows.Err()
}

// JobRunID finds the newest retained SQL for a fully identified History job.
func (r *PickerReader) JobRunID(ctx context.Context, project, location, jobID string) (int64, error) {
	var id int64
	err := r.db.QueryRowContext(ctx, "SELECT id FROM runs WHERE project=? AND location=? AND job_id=? AND sql!='' ORDER BY id DESC LIMIT 1", project, location, jobID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// RunText resolves a retained local run on demand.
func (r *PickerReader) RunText(ctx context.Context, id int64) (string, error) {
	var body string
	err := r.db.QueryRowContext(ctx, "SELECT sql FROM runs WHERE id=?", id).Scan(&body)
	return body, err
}

// ErrPickerQueryChanged reports that a selected query was replaced or edited.
var ErrPickerQueryChanged = errors.New("the selected query has changed; search again")

// PickerDocument holds a query and the identity of the descriptor that supplied its bytes.
// An editor buffer has no disk version.
type PickerDocument struct {
	Query   SavedQuery
	SQL     string
	Version os.FileInfo
}

// SamePickerVersion compares both file identity and the version used for match offsets.
func SamePickerVersion(before, after os.FileInfo) bool {
	return before != nil && after != nil && os.SameFile(before, after) &&
		before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

// ReadPickerDocument reads a whole query or just its header. The byte count
// includes malformed headers and partial reads so a caller can debit its budget.
func ReadPickerDocument(ctx context.Context, path string, remaining int64, headerOnly bool) (PickerDocument, int64, error) {
	if err := ctx.Err(); err != nil {
		return PickerDocument{}, 0, err
	}
	f, info, err := fsbound.OpenRegular(path)
	if err != nil {
		return PickerDocument{}, 0, err
	}
	defer f.Close()
	if info.Size() > MaxQueryBytes {
		return PickerDocument{}, 0, errors.New("oversized query")
	}
	var data []byte
	if headerOnly {
		data, err = pickerHeader(ctx, f, min(remaining, int64(MaxQueryBytes)))
	} else {
		data, err = fsbound.ReadOpenContext(ctx, f, info, min(remaining, int64(MaxQueryBytes)))
	}
	used := int64(len(data))
	if err != nil {
		return PickerDocument{}, used, err
	}
	meta, body, err := parseQuery(path, data)
	if headerOnly {
		body = ""
	}
	return PickerDocument{meta, body, info}, used, err
}

// pickerHeader reads only a prefix of an ordinary query and continues through
// long bqui headers. Keep reading past the first block when a delimiter straddles it.
func pickerHeader(ctx context.Context, f *os.File, remaining int64) ([]byte, error) {
	var data []byte
	var block [4096]byte
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return data, err
		}
		n, err := f.Read(block[:min(remaining, int64(len(block)))])
		prev := len(data)
		data = append(data, block[:n]...)
		remaining -= int64(n)
		if err != nil && !errors.Is(err, io.EOF) {
			return data, err
		}
		if len(data) >= len(headerOpen) && !bytes.HasPrefix(data, []byte(headerOpen)) {
			return data, nil
		}
		if bytes.Contains(data[max(0, prev-len(headerClose)+1):], []byte(headerClose)) || errors.Is(err, io.EOF) {
			return data, nil
		}
	}
	info, err := f.Stat()
	if err != nil {
		return data, err
	}
	if int64(len(data)) < info.Size() {
		return data, fsbound.ErrTooLarge
	}
	return data, nil
}

// PickerQuery returns the body of a bounded full query read.
func PickerQuery(ctx context.Context, path string, remaining int64) (string, int64, error) {
	doc, used, err := ReadPickerDocument(ctx, path, remaining, false)
	return doc.SQL, used, err
}

// PickerQueryID returns a saved query's ID without opening special files.
func PickerQueryID(path string) (string, error) {
	doc, _, err := ReadPickerDocument(context.Background(), path, MaxQueryBytes, true)
	return doc.Query.ID, err
}

// SnapshotText verifies the version still belongs to the selected file.
func (r *PickerReader) SnapshotText(ctx context.Context, fileID string, id int64, keep int) (string, error) {
	var text string
	err := r.db.QueryRowContext(ctx, "SELECT text FROM snapshots WHERE "+visibleSnapshot, id, fileID, fileID, keep).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSnapshotGone
	}
	return text, err
}

// The same statement verifies both identity and current per-file visibility.
const visibleSnapshot = "id=? AND file_id=? AND id IN (SELECT id FROM snapshots WHERE file_id=? ORDER BY id DESC LIMIT ?)"

// QueryPreview reads a bounded window of the saved SQL. For a name hit
// the body start is still unknown, so parse just the library header.
func QueryPreview(path string, header, offset, size int, located bool) (string, error) {
	return PickerQueryPreview(context.Background(), path, nil, "", header, offset, size, located)
}

// PickerQueryPreview checks the captured file version on the same descriptor
// that supplies the preview. Name hits first resolve their optional header.
func PickerQueryPreview(ctx context.Context, path string, version os.FileInfo, id string, header, offset, size int, located bool) (string, error) {
	f, info, err := fsbound.OpenRegular(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if version != nil && !SamePickerVersion(version, info) {
		return "", ErrPickerQueryChanged
	}
	if info.Size() > MaxQueryBytes {
		return "", errors.New("oversized query")
	}
	if !located || id != "" && version == nil {
		header, err = pickerBodyOffset(ctx, f, path, id)
		if err != nil {
			return "", err
		}
	}
	buf := make([]byte, size)
	n, err := f.ReadAt(buf, int64(header)+int64(offset))
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return string(buf[:n]), err
}

func pickerBodyOffset(ctx context.Context, f *os.File, path, id string) (int, error) {
	head, e := pickerHeader(ctx, f, MaxQueryBytes)
	if e != nil {
		return 0, e
	}
	meta, body, e := parseQuery(path, head)
	if e != nil {
		return 0, e
	}
	if id != "" && meta.ID != id {
		return 0, ErrPickerQueryChanged
	}
	header := len(head) - len(body)
	// parseQuery optionally consumes a second newline following the closing
	// delimiter. It may lie just outside the last header block.
	if header == len(head) && bytes.HasSuffix(head, []byte(headerClose)) {
		var following [1]byte
		if n, _ := f.ReadAt(following[:], int64(header)); n == 1 && following[0] == '\n' {
			header++
		}
	}
	return header, nil
}

// RunPreview reads a byte window without copying a full SQLite run into Go.
func (r *PickerReader) RunPreview(ctx context.Context, id int64, offset, size int) (string, error) {
	var body string
	err := r.db.QueryRowContext(ctx, "SELECT substr(CAST(sql AS BLOB),?,?) FROM runs WHERE id=?", offset+1, size, id).Scan(&body)
	return body, err
}

// SnapshotPreview checks visibility in the same statement as the byte-range read.
func (r *PickerReader) SnapshotPreview(ctx context.Context, fileID string, id int64, offset, size, keep int) (string, error) {
	var body string
	err := r.db.QueryRowContext(ctx, "SELECT substr(CAST(text AS BLOB),?,?) FROM snapshots WHERE "+visibleSnapshot, offset+1, size, id, fileID, fileID, keep).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSnapshotGone
	}
	return body, err
}
