package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/paulourio/bqui/internal/fsbound"
)

const (
	runPageSize      = 128
	runBodyPageSize  = 32
	snapshotPageSize = 128
)

// maxWalkSnapshots overrides DefaultSnapshotLimits.TotalRows in tests when positive.
var maxWalkSnapshots int

// PickerReader owns a read-only connection. Slow searches do not occupy the
// connection used by autosave. Each page releases its cursor before delivery.
type PickerReader struct{ db *sql.DB }

// PickerRun is one retained local run row scanned for the picker.
type PickerRun struct {
	ID                                                        int64
	FileID, Project, Location, JobID, State, User, SQL, Error string
	Taken                                                     time.Time
	// Elapsed is how long the run took; zero while it runs.
	Elapsed time.Duration
}

// PickerSnapshot is one kept query version row scanned for the picker.
type PickerSnapshot struct {
	ID             int64
	FileID, Source string
	Taken          time.Time
}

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
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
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

// WalkPickerQueries streams query names and custom display titles across root
// and nested non-skipped folders up to fsbound.DefaultLimits.MaxDepth, matching
// the sidebar tree (including regular-file symlinks, never directory symlinks,
// devices or pipes).
func (l *Library) WalkPickerQueries(ctx context.Context, visit func(Query)) (bool, error) {
	meta, _ := l.AnchorStore().Meta()
	w := pickerTreeWalker{
		ctx:      ctx,
		lib:      l,
		meta:     meta,
		visit:    visit,
		left:     DefaultFindLimits.MaxEntries,
		maxDepth: fsbound.DefaultLimits.MaxDepth,
	}

	entries, cut, err := fsbound.ReadDir(l.Root, w.left)
	if err != nil {
		return false, err
	}
	w.cut = cut
	w.left -= len(entries)

	err = w.walkDir(l.Root, "", 0, entries)

	return w.cut, err
}

type pickerTreeWalker struct {
	ctx      context.Context
	lib      *Library
	meta     TreeMeta
	visit    func(Query)
	left     int
	maxDepth int
	cut      bool
}

func (w *pickerTreeWalker) walkDir(dirPath, relDir string, depth int, es []fs.DirEntry) error {
	dirs := dirsOf(es)
	qFiles := w.sortedQueryFiles(dirPath, es)
	saved := w.meta.OrderOf(w.lib.anchorRelDir(dirPath))

	for _, item := range buildEntryOrder(dirs, qFiles, saved) {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if !item.isDir {
			w.visitFile(dirPath, relDir, qFiles[item.idx])
			continue
		}
		stop, err := w.visitSubdir(dirPath, relDir, dirs[item.idx], depth)
		if err != nil || stop {
			return err
		}
	}

	return nil
}

func (w *pickerTreeWalker) sortedQueryFiles(dirPath string, es []fs.DirEntry) []fs.DirEntry {
	exts := w.lib.queryExts()
	qFiles := treeQueries(es, exts)
	slices.SortFunc(qFiles, func(a, b fs.DirEntry) int {
		sa, _, _ := cutQueryExt(a.Name(), exts)
		sb, _, _ := cutQueryExt(b.Name(), exts)
		ta := w.lib.titleFromMeta(w.meta, filepath.Join(dirPath, a.Name()), sa)
		if ta == "" {
			ta = sa
		}
		tb := w.lib.titleFromMeta(w.meta, filepath.Join(dirPath, b.Name()), sb)
		if tb == "" {
			tb = sb
		}
		if c := compareNames(ta, tb); c != 0 {
			return c
		}
		return compareNames(sa, sb)
	})

	return qFiles
}

func (w *pickerTreeWalker) visitFile(dirPath, relDir string, f fs.DirEntry) {
	path := filepath.Join(dirPath, f.Name())
	info, ok := pickerRegular(f)
	if !ok {
		return
	}
	stem, _, _ := cutQueryExt(f.Name(), w.lib.queryExts())
	q := Query{
		Name:     stem,
		Title:    w.lib.titleFromMeta(w.meta, path, stem),
		Path:     path,
		Workbook: relDir,
	}
	if info != nil {
		q.Modified = info.ModTime()
	}
	w.visit(q)
}

func (w *pickerTreeWalker) visitSubdir(dirPath, relDir, subName string, depth int) (stop bool, err error) {
	if depth+1 > w.maxDepth {
		w.cut = true
		return false, nil
	}
	subPath := filepath.Join(dirPath, subName)
	subRel := joinSlash(relDir, subName)
	// With no entries left, ReadDir still tells an empty folder (nothing
	// left out) from one that holds an entry (cut).
	subEntries, trunc, rerr := fsbound.ReadDir(subPath, w.left)
	if rerr != nil {
		w.cut = true
		return false, nil //nolint:nilerr // unreadable subfolder marks cut and continues
	}
	w.cut = w.cut || trunc
	w.left -= len(subEntries)
	if err := w.walkDir(subPath, subRel, depth+1, subEntries); err != nil {
		return true, err
	}

	return w.cut && w.left <= 0, nil
}

// pickerRegular reports whether entry is a regular file and returns its
// info (nil when it cannot be read). A symbolic link is skipped, as the
// library's listings skip it.
func pickerRegular(entry os.DirEntry) (fs.FileInfo, bool) {
	if !entry.Type().IsRegular() {
		return nil, false
	}
	info, err := entry.Info()
	if err != nil {
		return nil, true
	}
	return info, true
}

// ReadPickerQuery reads either a query's 64 KiB header or the full file up to
// min(remaining, MaxQueryBytes), returning the parsed metadata, optional SQL
// body, and bytes read so the caller can debit its scan budget.
func ReadPickerQuery(path string, remaining int64, headerOnly bool) (SavedQuery, string, int64, error) {
	if remaining <= 0 {
		return SavedQuery{}, "", 0, fsbound.ErrTooLarge
	}
	if headerOnly {
		data, err := fsbound.ReadHead(path, int(min(remaining, int64(listHeadBytes))))
		used := int64(len(data))
		if err != nil {
			return SavedQuery{}, "", used, err
		}
		meta, _, err := parseQueryBytes(path, data, false, nil)
		return meta, "", used, err
	}
	data, err := fsbound.ReadFile(path, min(remaining, int64(MaxQueryBytes)))
	used := int64(len(data))
	if err != nil {
		return SavedQuery{}, "", used, err
	}
	meta, body, err := parseQueryBytes(path, data, true, nil)
	return meta, body, used, err
}

// HasSnapshots avoids reading library headers when there are no saved versions.
func (r *PickerReader) HasSnapshots(ctx context.Context) (bool, error) {
	var anyRows bool
	err := r.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM snapshots)").Scan(&anyRows)
	return anyRows, err
}

// WalkRuns pages through retained local runs newest first, loading the
// requested text columns within MaxRunTextBytes.
func (r *PickerReader) WalkRuns(ctx context.Context, withSQL, withError bool, visit func(PickerRun) bool) (truncated bool, err error) {
	size := runPageSize
	withBody := withSQL || withError
	if withBody {
		size = runBodyPageSize
	}

	stmt, err := r.db.PrepareContext(ctx, walkRunsQuery(withSQL, withError))
	if err != nil {
		return false, err
	}
	defer stmt.Close()

	maxRuns := maxStoredRuns
	cursor := int64(1<<63 - 1)
	var total int64
	count := 0
	buf := make([]PickerRun, 0, size)
	var (
		item         PickerRun
		stamp        int64
		rowOversized bool
	)

	for {
		var pageOversized bool
		buf, pageOversized, err = scanRunPage(ctx, stmt, cursor, size, withBody, buf[:0], &item, &stamp, &rowOversized)
		if err != nil {
			return false, err
		}
		if pageOversized {
			truncated = true
		}

		var stop, cut bool
		cursor, count, total, stop, cut, err = deliverRunPage(ctx, buf, cursor, count, maxRuns, total, visit)
		if err != nil {
			return false, err
		}
		if cut {
			return true, nil
		}
		if stop || len(buf) < size {
			return truncated, nil
		}
	}
}

func walkRunsQuery(withSQL, withError bool) string {
	switch {
	case withSQL && withError:
		return `SELECT id, file_id, project, location, job_id, state, user_email, started, elapsed_ms,
			CASE WHEN octet_length(sql) <= ?3 THEN sql ELSE '' END,
			CASE WHEN octet_length(error) <= ?3 THEN error ELSE '' END,
			octet_length(sql) > ?3 OR octet_length(error) > ?3
			FROM runs WHERE id < ?1 ORDER BY id DESC LIMIT ?2`
	case withSQL:
		return `SELECT id, file_id, project, location, job_id, state, user_email, started, elapsed_ms,
			CASE WHEN octet_length(sql) <= ?3 THEN sql ELSE '' END,
			'',
			octet_length(sql) > ?3
			FROM runs WHERE id < ?1 ORDER BY id DESC LIMIT ?2`
	case withError:
		return `SELECT id, file_id, project, location, job_id, state, user_email, started, elapsed_ms,
			'',
			CASE WHEN octet_length(error) <= ?3 THEN error ELSE '' END,
			octet_length(error) > ?3
			FROM runs WHERE id < ?1 ORDER BY id DESC LIMIT ?2`
	default:
		return `SELECT id, file_id, project, location, job_id, state, user_email, started, elapsed_ms, '', '', 0
			FROM runs WHERE id < ?1 ORDER BY id DESC LIMIT ?2`
	}
}

func deliverRunPage(
	ctx context.Context,
	buf []PickerRun,
	cursor int64,
	count, maxRuns int,
	total int64,
	visit func(PickerRun) bool,
) (nextCursor int64, nextCount int, nextTotal int64, stop, cut bool, err error) {
	for _, row := range buf {
		cursor = row.ID
		count++
		if count > maxRuns {
			return cursor, count, total, true, true, nil
		}
		total += int64(len(row.SQL)) + int64(len(row.Error))
		if total > DefaultFindLimits.MaxBytes {
			return cursor, count, total, true, true, nil
		}
		if err = ctx.Err(); err != nil {
			return cursor, count, total, true, false, err
		}
		if !visit(row) {
			return cursor, count, total, true, true, nil
		}
	}
	return cursor, count, total, false, false, nil
}

func scanRunPage(
	ctx context.Context,
	stmt *sql.Stmt,
	cursor int64,
	size int,
	withBody bool,
	buf []PickerRun,
	item *PickerRun,
	stamp *int64,
	rowOversized *bool,
) ([]PickerRun, bool, error) {
	var elapsedMs int64
	var (
		rows *sql.Rows
		err  error
	)
	if withBody {
		rows, err = stmt.QueryContext(ctx, cursor, size, MaxRunTextBytes)
	} else {
		rows, err = stmt.QueryContext(ctx, cursor, size)
	}
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	oversized := false
	for rows.Next() {
		if err = rows.Scan(
			&item.ID, &item.FileID, &item.Project, &item.Location, &item.JobID,
			&item.State, &item.User, stamp, &elapsedMs, &item.SQL, &item.Error, rowOversized,
		); err != nil {
			return nil, false, err
		}
		item.Taken = time.UnixMilli(*stamp)
		item.Elapsed = time.Duration(elapsedMs) * time.Millisecond
		if *rowOversized {
			oversized = true
		}
		buf = append(buf, *item)
	}
	return buf, oversized, rows.Err()
}

// WalkSnapshots pages through kept snapshots newest first, capped at
// DefaultSnapshotLimits.TotalRows.
func (r *PickerReader) WalkSnapshots(ctx context.Context, visit func(PickerSnapshot) bool) (truncated bool, err error) {
	stmt, err := r.db.PrepareContext(ctx, `SELECT id, file_id, source, taken FROM snapshots WHERE id < ? ORDER BY id DESC LIMIT ?`)
	if err != nil {
		return false, err
	}
	defer stmt.Close()

	maxRows := DefaultSnapshotLimits.TotalRows
	if maxWalkSnapshots > 0 {
		maxRows = maxWalkSnapshots
	}

	cursor := int64(1<<63 - 1)
	count := 0
	buf := make([]PickerSnapshot, 0, snapshotPageSize)
	var (
		item  PickerSnapshot
		stamp int64
	)

	for {
		buf, err = scanSnapshotPage(ctx, stmt, cursor, snapshotPageSize, buf[:0], &item, &stamp)
		if err != nil {
			return false, err
		}
		for _, row := range buf {
			cursor = row.ID
			count++
			if count > maxRows {
				return true, nil
			}
			if err = ctx.Err(); err != nil {
				return false, err
			}
			if !visit(row) {
				return true, nil
			}
		}
		if len(buf) < snapshotPageSize {
			return false, nil
		}
	}
}

func scanSnapshotPage(
	ctx context.Context,
	stmt *sql.Stmt,
	cursor int64,
	size int,
	buf []PickerSnapshot,
	item *PickerSnapshot,
	stamp *int64,
) ([]PickerSnapshot, error) {
	rows, err := stmt.QueryContext(ctx, cursor, size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		if err = rows.Scan(&item.ID, &item.FileID, &item.Source, stamp); err != nil {
			return nil, err
		}
		item.Taken = time.UnixMilli(*stamp)
		buf = append(buf, *item)
	}
	return buf, rows.Err()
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

// RunText resolves a retained local run on demand within MaxRunTextBytes.
func (r *PickerReader) RunText(ctx context.Context, id int64) (string, error) {
	var body string
	var oversized bool
	err := r.db.QueryRowContext(ctx,
		`SELECT CASE WHEN octet_length(sql) <= ?1 THEN sql ELSE '' END, octet_length(sql) > ?1 FROM runs WHERE id = ?2`,
		MaxRunTextBytes, id,
	).Scan(&body, &oversized)
	if err != nil {
		return "", err
	}
	if oversized {
		return "", fmt.Errorf("store: run SQL is over the %d KiB limit: %w", MaxRunTextBytes>>10, fsbound.ErrTooLarge)
	}
	return body, nil
}

// SnapshotText verifies the version still belongs to the selected file and
// returns its text within MaxSnapshotBytes.
func (r *PickerReader) SnapshotText(ctx context.Context, fileID string, id int64, keep int) (string, error) {
	var text string
	var oversized bool
	err := r.db.QueryRowContext(ctx,
		`SELECT CASE WHEN octet_length(text) <= ?1 THEN text ELSE '' END, octet_length(text) > ?1
		FROM snapshots
		WHERE id = ?2 AND file_id = ?3 AND id IN (SELECT id FROM snapshots WHERE file_id = ?3 ORDER BY id DESC LIMIT ?4)`,
		MaxSnapshotBytes, id, fileID, keep,
	).Scan(&text, &oversized)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSnapshotGone
	}
	if err != nil {
		return "", err
	}
	if oversized {
		return "", fmt.Errorf("store: snapshot text is over the %d MiB limit: %w", MaxSnapshotBytes>>20, fsbound.ErrTooLarge)
	}
	return text, nil
}
