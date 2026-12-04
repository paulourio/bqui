package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Bounds of the saved result column styles.
const (
	// MaxColumnStylesBytes caps one key's record (colstyle.MaxBytes).
	MaxColumnStylesBytes = 16 << 10
	// MaxColumnStyleKeyBytes caps a key: a file ID or "table:" plus a
	// table path.
	MaxColumnStyleKeyBytes = 2048
	// MaxColumnStyleRecords caps the saved records; saving past it evicts
	// the least recently used.
	MaxColumnStyleRecords = 2000
	// ColumnStylesUnused is how long a record may go unused before
	// CleanColumnStyles deletes it.
	ColumnStylesUnused = 180 * 24 * time.Hour

	columnStylesDeleteBatch = 500
)

// ErrColumnStylesTooLarge is returned for a record over
// MaxColumnStylesBytes or a key over MaxColumnStyleKeyBytes; the saved
// record is kept.
var ErrColumnStylesTooLarge = errors.New("store: column styles too large")

// columnStylesTablePrefix starts the key of a table preview's styles; a
// key without it is a query file ID, whose styles now live in the
// query's sidecar (a record under one is read once, to move it there).
const columnStylesTablePrefix = "table:"

// ColumnStylesTableKey is the key of a table preview's column styles.
func ColumnStylesTableKey(project, dataset, table string) string {
	return columnStylesTablePrefix + project + "." + dataset + "." + table
}

// IsColumnStylesTableKey reports whether key is a table preview's.
func IsColumnStylesTableKey(key string) bool { return strings.HasPrefix(key, columnStylesTablePrefix) }

func checkColumnStyles(key string, data []byte) error {
	switch {
	case key == "":
		return errors.New("store: column styles need a key")
	case len(key) > MaxColumnStyleKeyBytes:
		return fmt.Errorf("%w: the key of %d bytes exceeds the %d-byte key limit", ErrColumnStylesTooLarge, len(key), MaxColumnStyleKeyBytes)
	case len(data) > MaxColumnStylesBytes:
		return fmt.Errorf("%w: the record of %d bytes exceeds the %d-byte record limit", ErrColumnStylesTooLarge, len(data), MaxColumnStylesBytes)
	}

	return nil
}

// SaveColumnStyles saves key's record as used at now. Past
// MaxColumnStyleRecords it deletes the least recently used records,
// never the one just saved.
func (d *DB) SaveColumnStyles(ctx context.Context, key string, data []byte, now time.Time) error {
	if err := checkColumnStyles(key, data); err != nil {
		return err
	}

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: save column styles: %w", err)
	}

	ms := now.UnixMilli()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO column_styles (key, updated, last_used, data) VALUES (?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET updated = excluded.updated, last_used = excluded.last_used, data = excluded.data`,
		key, ms, ms, data)
	if err == nil {
		_, err = tx.ExecContext(ctx, `
			DELETE FROM column_styles WHERE key IN (
				SELECT key FROM column_styles WHERE key != ? ORDER BY last_used, key
				LIMIT max(0, (SELECT count(*) FROM column_styles) - ?))`, key, MaxColumnStyleRecords)
	}

	if err != nil {
		_ = tx.Rollback()

		return fmt.Errorf("store: save column styles: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: save column styles: %w", err)
	}

	return nil
}

// ColumnStyles returns key's record, or nil when there is none.
func (d *DB) ColumnStyles(ctx context.Context, key string) ([]byte, error) {
	var data []byte

	err := d.db.QueryRowContext(ctx, `SELECT data FROM column_styles WHERE key = ?`, key).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("store: column styles: %w", err)
	}

	return data, nil
}

// TouchColumnStyles marks key's record as used at now.
func (d *DB) TouchColumnStyles(ctx context.Context, key string, now time.Time) error {
	if _, err := d.db.ExecContext(ctx, `UPDATE column_styles SET last_used = ? WHERE key = ?`, now.UnixMilli(), key); err != nil {
		return fmt.Errorf("store: touch column styles: %w", err)
	}

	return nil
}

// ForgetColumnStyles deletes key's record.
func (d *DB) ForgetColumnStyles(ctx context.Context, key string) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM column_styles WHERE key = ?`, key); err != nil {
		return fmt.Errorf("store: forget column styles: %w", err)
	}

	return nil
}

// ClearTableColumnStyles deletes the records of table previews (at most
// MaxColumnStyleRecords, so one transaction); queries' are kept.
func (d *DB) ClearTableColumnStyles(ctx context.Context) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM column_styles WHERE key LIKE ?`, columnStylesTablePrefix+"%"); err != nil {
		return fmt.Errorf("store: clear column styles: %w", err)
	}

	return nil
}

// CleanColumnStyles deletes the records unused for longer than
// ColumnStylesUnused before now, in batches of 500 per transaction so a
// large cleanup never holds the database long. It returns how many it
// deleted.
func (d *DB) CleanColumnStyles(ctx context.Context, now time.Time) (int, error) {
	before := now.Add(-ColumnStylesUnused).UnixMilli()
	total := 0

	for {
		res, err := d.db.ExecContext(ctx, `
			DELETE FROM column_styles WHERE key IN (
				SELECT key FROM column_styles WHERE last_used < ? LIMIT ?)`, before, columnStylesDeleteBatch)
		if err != nil {
			return total, fmt.Errorf("store: clean column styles: %w", err)
		}

		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("store: clean column styles: %w", err)
		}

		total += int(n)

		if n < columnStylesDeleteBatch {
			return total, nil
		}
	}
}
