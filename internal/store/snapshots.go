package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Snapshot sources.
const (
	SnapshotRun  = "run"
	SnapshotSave = "save"
)

const (
	// MaxSnapshotBytes caps one snapshot's text; a larger text is not kept.
	MaxSnapshotBytes = 1 << 20
	// DefaultSnapshotKeep is how many snapshots per query are kept by default.
	DefaultSnapshotKeep = 20
	// MaxSnapshotKeep is the largest keep count the setting accepts.
	MaxSnapshotKeep = 100

	snapshotPreviewRunes = 80
	snapshotDeleteBatch  = 500
)

var (
	// ErrSnapshotTooLarge is returned for a text over MaxSnapshotBytes.
	ErrSnapshotTooLarge = errors.New("store: a snapshot keeps at most 1 MiB of text")
	// ErrSnapshotGone is returned for a snapshot that is not (or no longer)
	// kept for the file.
	ErrSnapshotGone = errors.New("store: snapshot is no longer kept")
)

// Snapshot is one kept version of a query file's text, without the text.
type Snapshot struct {
	ID      int64
	FileID  string
	Taken   time.Time
	Source  string // SnapshotRun or SnapshotSave
	Bytes   int
	Lines   int
	Preview string // first non-blank line, at most 80 runes
}

// SnapshotLimits bounds what AddSnapshot keeps.
type SnapshotLimits struct {
	Keep       int   // per file, newest first; 0 keeps none (AddSnapshot is a no-op)
	MaxBytes   int   // one snapshot's text
	FileBytes  int64 // per file
	TotalBytes int64 // whole table
	TotalRows  int   // whole table
}

// DefaultSnapshotLimits are the limits the app uses, with Keep from the
// setting.
var DefaultSnapshotLimits = SnapshotLimits{
	Keep:       DefaultSnapshotKeep,
	MaxBytes:   MaxSnapshotBytes,
	FileBytes:  16 << 20,
	TotalBytes: 128 << 20,
	TotalRows:  10_000,
}

// AddSnapshot keeps text as fileID's newest snapshot unless it is blank or
// equal (by hash, after normalization) to the newest one, then evicts the
// oldest rows over lim: per file first, then across the table. The new row
// is never evicted. It reports whether a row was added.
func (d *DB) AddSnapshot(ctx context.Context, fileID, source, text string, at time.Time, lim SnapshotLimits) (bool, error) {
	if lim.Keep <= 0 || fileID == "" {
		return false, nil
	}

	if len(text) > lim.MaxBytes {
		return false, ErrSnapshotTooLarge
	}

	text = normalizeSnapshot(text)
	if strings.TrimSpace(text) == "" {
		return false, nil
	}

	hash := snapshotHash(text)

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: add snapshot: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var newest []byte

	err = tx.QueryRowContext(ctx, `SELECT hash FROM snapshots WHERE file_id = ? ORDER BY id DESC LIMIT 1`, fileID).Scan(&newest)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("store: add snapshot: %w", err)
	}

	if bytes.Equal(newest, hash) {
		return false, nil
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO snapshots (file_id, taken, source, bytes, lines, hash, preview, text)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		fileID, at.UnixMilli(), source, len(text), strings.Count(text, "\n")+1, hash, snapshotPreview(text), text)
	if err != nil {
		return false, fmt.Errorf("store: add snapshot: %w", err)
	}

	newID, err := res.LastInsertId()
	if err != nil {
		return false, fmt.Errorf("store: add snapshot: %w", err)
	}

	if err := evictSnapshots(ctx, tx, fileID, newID, lim); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: add snapshot: %w", err)
	}

	return true, nil
}

// evictSnapshots deletes the rows over lim: fileID's oldest past Keep or
// FileBytes, then the table's oldest past TotalRows or TotalBytes. Row
// newID (just added) is never deleted.
func evictSnapshots(ctx context.Context, tx *sql.Tx, fileID string, newID int64, lim SnapshotLimits) error {
	rows, err := sizedRows(ctx, tx, `SELECT id, bytes FROM snapshots WHERE file_id = ? ORDER BY id DESC`, fileID)
	if err != nil {
		return err
	}

	if err = deleteSnapshots(ctx, tx, overflow(rows, lim.Keep, lim.FileBytes)); err != nil {
		return err
	}

	var (
		count int
		total float64
	)

	if err = tx.QueryRowContext(ctx, `SELECT count(*), total(bytes) FROM snapshots`).Scan(&count, &total); err != nil {
		return fmt.Errorf("store: evict snapshots: %w", err)
	}

	ids, _, err := oldestOver(ctx, tx, newID, count-lim.TotalRows, int64(total)-lim.TotalBytes)
	if err != nil {
		return err
	}

	return deleteSnapshots(ctx, tx, ids)
}

// oldestOver picks the table's oldest rows, excluding newID, until at
// least extraRows rows and extraBytes bytes are picked. It reads rows
// oldest first and stops there, so a full table costs the rows evicted
// (plus none), not a scan of all of them. It also reports how many rows it
// read (tests). The prefix sums are monotone, so this picks what overflow
// would cut from the newest-first list.
func oldestOver(ctx context.Context, tx *sql.Tx, newID int64, extraRows int, extraBytes int64) ([]int64, int, error) {
	if extraRows <= 0 && extraBytes <= 0 {
		return nil, 0, nil
	}

	rows, err := tx.QueryContext(ctx, `SELECT id, bytes FROM snapshots WHERE id != ? ORDER BY id`, newID)
	if err != nil {
		return nil, 0, fmt.Errorf("store: evict snapshots: %w", err)
	}
	defer rows.Close()

	var (
		ids    []int64
		picked int64
		read   int
	)

	for (len(ids) < extraRows || picked < extraBytes) && rows.Next() {
		var r sizedRow
		if err := rows.Scan(&r.id, &r.bytes); err != nil {
			return nil, read, fmt.Errorf("store: evict snapshots: %w", err)
		}

		read++
		ids = append(ids, r.id)
		picked += r.bytes
	}

	if err := rows.Err(); err != nil {
		return nil, read, fmt.Errorf("store: evict snapshots: %w", err)
	}

	return ids, read, nil
}

func sizedRows(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]sizedRow, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: evict snapshots: %w", err)
	}
	defer rows.Close()

	var out []sizedRow

	for rows.Next() {
		var r sizedRow
		if err := rows.Scan(&r.id, &r.bytes); err != nil {
			return nil, fmt.Errorf("store: evict snapshots: %w", err)
		}

		out = append(out, r)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: evict snapshots: %w", err)
	}

	return out, nil
}

func deleteSnapshots(ctx context.Context, tx *sql.Tx, ids []int64) error {
	for len(ids) > 0 {
		n := min(len(ids), snapshotDeleteBatch)
		args := make([]any, n)

		for i, id := range ids[:n] {
			args[i] = id
		}

		q := `DELETE FROM snapshots WHERE id IN (?` + strings.Repeat(`, ?`, n-1) + `)` //nolint:gosec // only placeholders are concatenated
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return fmt.Errorf("store: evict snapshots: %w", err)
		}

		ids = ids[n:]
	}

	return nil
}

// Snapshots lists fileID's snapshots newest first, at most limit. It never
// reads the text. A negative limit is ErrNegativeLimit, as for the runs.
func (d *DB) Snapshots(ctx context.Context, fileID string, limit int) ([]Snapshot, error) {
	if limit < 0 {
		return nil, fmt.Errorf("store: snapshots: %w (%d)", ErrNegativeLimit, limit)
	}

	if limit == 0 || fileID == "" {
		return nil, nil
	}

	rows, err := d.db.QueryContext(ctx, `
		SELECT id, file_id, taken, source, bytes, lines, preview
		FROM snapshots WHERE file_id = ? ORDER BY id DESC LIMIT ?`, fileID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: snapshots: %w", err)
	}
	defer rows.Close()

	var out []Snapshot

	for rows.Next() {
		var (
			s     Snapshot
			taken int64
		)

		if err := rows.Scan(&s.ID, &s.FileID, &taken, &s.Source, &s.Bytes, &s.Lines, &s.Preview); err != nil {
			return nil, fmt.Errorf("store: snapshots: %w", err)
		}

		s.Taken = time.UnixMilli(taken)
		out = append(out, s)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: snapshots: %w", err)
	}

	return out, nil
}

// SnapshotText returns one snapshot's text. It fails with ErrSnapshotGone
// when id is not (or no longer) a snapshot of fileID.
func (d *DB) SnapshotText(ctx context.Context, fileID string, id int64) (string, error) {
	var text string

	err := d.db.QueryRowContext(ctx, `SELECT text FROM snapshots WHERE id = ? AND file_id = ?`, id, fileID).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSnapshotGone
	}

	if err != nil {
		return "", fmt.Errorf("store: snapshot text: %w", err)
	}

	return text, nil
}

// SameSnapshotText reports whether two texts are the same version: equal
// after dropping trailing newlines, the rule saves follow.
func SameSnapshotText(a, b string) bool { return normalizeSnapshot(a) == normalizeSnapshot(b) }

// normalizeSnapshot drops trailing newlines, as WriteQuery does, so a save
// that only adds the final newline is not a new version.
func normalizeSnapshot(text string) string { return strings.TrimRight(text, "\n") }

func snapshotHash(text string) []byte {
	h := sha256.Sum256([]byte(normalizeSnapshot(text)))

	return h[:]
}

// snapshotPreview is text's first non-blank line, trimmed and cut at
// snapshotPreviewRunes runes with "…" when cut.
func snapshotPreview(text string) string {
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		return cutRunes(line, snapshotPreviewRunes)
	}

	return ""
}

// cutRunes cuts s to at most n runes, appending "…" when it cuts.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}

	i := 0
	for cut := range s {
		if i == n {
			return s[:cut] + "…"
		}

		i++
	}

	return s
}

type sizedRow struct {
	id    int64
	bytes int64
}

// overflow keeps the longest prefix of rows (newest first) whose count is
// at most maxRows and whose bytes sum to at most maxBytes, always including
// the newest row, and returns the IDs of the rest.
func overflow(rows []sizedRow, maxRows int, maxBytes int64) []int64 {
	if len(rows) == 0 {
		return nil
	}

	keep, sum := 1, rows[0].bytes
	for keep < len(rows) && keep < maxRows && sum+rows[keep].bytes <= maxBytes {
		sum += rows[keep].bytes
		keep++
	}

	out := make([]int64, 0, len(rows)-keep)
	for _, r := range rows[keep:] {
		out = append(out, r.id)
	}

	return out
}
