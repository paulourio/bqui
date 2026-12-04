package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// MaxChartPicksBytes caps one query's chart picks.
const MaxChartPicksBytes = 16 << 10

// ErrChartPicksTooLarge is returned for picks over MaxChartPicksBytes.
var ErrChartPicksTooLarge = errors.New("store: chart picks keep at most 16 KiB")

// The chart_picks table holds the picks earlier versions saved per query
// file ID. A query's picks now live in its sidecar: the app reads a
// record once, moves it there and deletes it.

// SaveChartPicks writes fileID's record as earlier versions did, last
// used at at (tests of the move to sidecars).
func (d *DB) SaveChartPicks(ctx context.Context, fileID string, data []byte, at time.Time) error {
	if data == nil {
		data = []byte{} // the column is NOT NULL
	}

	ms := at.UnixMilli()

	_, err := d.db.ExecContext(ctx, `
		INSERT INTO chart_picks (file_id, library, updated, last_used, gone_since, data)
		VALUES (?, '', ?, ?, 0, ?)
		ON CONFLICT(file_id) DO UPDATE SET updated=excluded.updated, last_used=excluded.last_used,
			gone_since=0, data=excluded.data`,
		fileID, ms, ms, data)
	if err != nil {
		return fmt.Errorf("store: save chart picks: %w", err)
	}

	return nil
}

// LoadChartPicks returns fileID's record; false when none.
func (d *DB) LoadChartPicks(ctx context.Context, fileID string) ([]byte, bool, error) {
	var data []byte

	err := d.db.QueryRowContext(ctx, `SELECT data FROM chart_picks WHERE file_id = ?`, fileID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("store: load chart picks: %w", err)
	}

	return data, true, nil
}

// DeleteChartPicks deletes fileID's record, if any.
func (d *DB) DeleteChartPicks(ctx context.Context, fileID string) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM chart_picks WHERE file_id = ?`, fileID); err != nil {
		return fmt.Errorf("store: delete chart picks: %w", err)
	}

	return nil
}
