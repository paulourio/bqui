package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// MaxChartPicksBytes caps one query's stored chart picks.
const MaxChartPicksBytes = 16 << 10

// ErrChartPicksTooLarge is returned for picks over ChartPicksLimits.MaxBytes;
// the previous record is kept.
var ErrChartPicksTooLarge = errors.New("store: chart picks keep at most 16 KiB")

// ChartPicksLimits bound the chart_picks table.
type ChartPicksLimits struct {
	MaxBytes   int           // one record's data
	MaxRecords int           // whole table; least recently used evicted
	Unused     time.Duration // delete records unused this long
	Gone       time.Duration // delete records this long after their query left its library
	Batch      int           // rows deleted or updated per transaction
}

// DefaultChartPicksLimits are the limits the app uses.
var DefaultChartPicksLimits = ChartPicksLimits{
	MaxBytes: MaxChartPicksBytes, MaxRecords: 2000,
	Unused: 180 * 24 * time.Hour, Gone: 30 * 24 * time.Hour, Batch: 500,
}

// ChartPicks is one query file's stored picks (opaque bytes: the
// chartdata JSON; the store never parses them).
type ChartPicks struct {
	FileID, Library   string
	Data              []byte
	Updated, LastUsed time.Time
	GoneSince         time.Time // zero while the query is in its library
}

// SaveChartPicks upserts fileID's picks (last used = updated = at, gone
// cleared), then evicts the least recently used records over
// lim.MaxRecords, never this one. Over lim.MaxBytes it returns
// ErrChartPicksTooLarge and keeps the previous record.
func (d *DB) SaveChartPicks(ctx context.Context, fileID, library string, data []byte, at time.Time, lim ChartPicksLimits) error {
	if len(data) > lim.MaxBytes {
		return ErrChartPicksTooLarge
	}

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: save chart picks: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if err := putChartPicks(ctx, tx, fileID, library, data, at); err != nil {
		return err
	}

	if err := evictChartPicks(ctx, tx, fileID, lim); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: save chart picks: %w", err)
	}

	return nil
}

func putChartPicks(ctx context.Context, tx *sql.Tx, fileID, library string, data []byte, at time.Time) error {
	if data == nil {
		data = []byte{} // the column is NOT NULL
	}

	ms := at.UnixMilli()

	_, err := tx.ExecContext(ctx, `
		INSERT INTO chart_picks (file_id, library, updated, last_used, gone_since, data)
		VALUES (?, ?, ?, ?, 0, ?)
		ON CONFLICT(file_id) DO UPDATE SET library=excluded.library, updated=excluded.updated,
			last_used=excluded.last_used, gone_since=0, data=excluded.data`,
		fileID, library, ms, ms, data)
	if err != nil {
		return fmt.Errorf("store: save chart picks: %w", err)
	}

	return nil
}

// evictChartPicks deletes the least recently used records (ties by rowid,
// so the oldest insert goes first) over lim.MaxRecords, never keep's,
// at most lim.Batch rows per statement.
func evictChartPicks(ctx context.Context, tx *sql.Tx, keep string, lim ChartPicksLimits) error {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM chart_picks`).Scan(&count); err != nil {
		return fmt.Errorf("store: evict chart picks: %w", err)
	}

	batch := max(lim.Batch, 1)

	for over := count - lim.MaxRecords; over > 0; {
		n := min(over, batch)

		res, err := tx.ExecContext(ctx, `
			DELETE FROM chart_picks WHERE rowid IN (
				SELECT rowid FROM chart_picks WHERE file_id != ? ORDER BY last_used, rowid LIMIT ?)`, keep, n)
		if err != nil {
			return fmt.Errorf("store: evict chart picks: %w", err)
		}

		deleted, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: evict chart picks: %w", err)
		}

		if deleted == 0 {
			break // only keep's record is left
		}

		over -= int(deleted)
	}

	return nil
}

// LoadChartPicks returns fileID's record, gone or not; false when none.
func (d *DB) LoadChartPicks(ctx context.Context, fileID string) (ChartPicks, bool, error) {
	p := ChartPicks{FileID: fileID}

	var updated, used, gone int64

	err := d.db.QueryRowContext(ctx, `
		SELECT library, updated, last_used, gone_since, data FROM chart_picks WHERE file_id = ?`, fileID).
		Scan(&p.Library, &updated, &used, &gone, &p.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return ChartPicks{}, false, nil
	}

	if err != nil {
		return ChartPicks{}, false, fmt.Errorf("store: load chart picks: %w", err)
	}

	p.Updated, p.LastUsed = time.UnixMilli(updated), time.UnixMilli(used)
	if gone != 0 {
		p.GoneSince = time.UnixMilli(gone)
	}

	return p, true, nil
}

// TouchChartPicks sets last used to at when it is older than at-every
// (so a burst of draws writes once) and clears gone. A missing record
// stays missing.
func (d *DB) TouchChartPicks(ctx context.Context, fileID string, at time.Time, every time.Duration) error {
	ms, stale := at.UnixMilli(), at.Add(-every).UnixMilli()

	_, err := d.db.ExecContext(ctx, `
		UPDATE chart_picks SET
			last_used = CASE WHEN last_used < ? THEN ? ELSE last_used END,
			gone_since = 0
		WHERE file_id = ? AND (last_used < ? OR gone_since != 0)`,
		stale, ms, fileID, stale)
	if err != nil {
		return fmt.Errorf("store: touch chart picks: %w", err)
	}

	return nil
}

// DeleteChartPicks deletes fileID's record, if any.
func (d *DB) DeleteChartPicks(ctx context.Context, fileID string) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM chart_picks WHERE file_id = ?`, fileID); err != nil {
		return fmt.Errorf("store: delete chart picks: %w", err)
	}

	return nil
}

// CopyChartPicks copies from's record to to (Duplicate), replacing any;
// false when from has none. Evicts like Save.
func (d *DB) CopyChartPicks(ctx context.Context, from, to, library string, at time.Time, lim ChartPicksLimits) (bool, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: copy chart picks: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var data []byte

	err = tx.QueryRowContext(ctx, `SELECT data FROM chart_picks WHERE file_id = ?`, from).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("store: copy chart picks: %w", err)
	}

	if err := putChartPicks(ctx, tx, to, library, data, at); err != nil {
		return false, err
	}

	if err := evictChartPicks(ctx, tx, to, lim); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: copy chart picks: %w", err)
	}

	return true, nil
}

// ClearChartPicks deletes every record.
func (d *DB) ClearChartPicks(ctx context.Context) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM chart_picks`); err != nil {
		return fmt.Errorf("store: clear chart picks: %w", err)
	}

	return nil
}
