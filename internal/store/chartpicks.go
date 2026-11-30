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
//
// Library is the name of the library whose tree shows the file, or ""
// for a file outside every library (opened from anywhere, saved
// elsewhere, in a workbook subfolder). Only records of a library are
// marked gone when its scan misses them; every record is subject to the
// unused rule and the MaxRecords cap.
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
// (so a burst of draws writes once) or after at (the clock went back),
// sets the library the file is in now ("" outside every library) and
// clears gone. A missing record stays missing.
func (d *DB) TouchChartPicks(ctx context.Context, fileID, library string, at time.Time, every time.Duration) error {
	ms, stale := at.UnixMilli(), at.Add(-every).UnixMilli()

	_, err := d.db.ExecContext(ctx, `
		UPDATE chart_picks SET
			last_used = CASE WHEN last_used < ? OR last_used > ? THEN ? ELSE last_used END,
			library = ?,
			gone_since = 0
		WHERE file_id = ? AND (last_used < ? OR last_used > ? OR gone_since != 0 OR library != ?)`,
		stale, ms, ms, library, fileID, stale, ms, library)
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

// CleanResult reports a cleanup pass.
type CleanResult struct {
	Unused, Gone     int // records deleted for each reason
	Marked, Returned int // gone marks set and cleared
	// Skipped: the library scan was cut, or found none of the library's
	// records; no gone marks were set, cleared or acted on.
	Skipped bool
	// ClockBack: a record was used or marked after now, so the clock went
	// back; those times were set to now and nothing was deleted.
	ClockBack bool
}

// CleanChartPicks deletes records unused for lim.Unused; then, when
// complete, marks library's records whose ID is not in present as gone
// since now, clears the mark of those present again, and deletes those
// gone for lim.Gone. Each step works in transactions of lim.Batch rows.
// Records of other libraries (a file outside any library has library
// "") are only subject to the unused rule.
//
// A complete scan that found none of library's recorded file IDs, while
// it has records, is taken as incomplete (Skipped): a library folder that
// moved away or an iCloud Documents switch leaves an empty folder (or one
// with only a fresh Untitled query), not deleted queries. The unused
// rule still applies.
//
// A last-used or gone time after now means the clock went back (or was
// ahead when it was written): such times are set to now, so the record
// ages from today, and the pass deletes nothing (ClockBack).
func (d *DB) CleanChartPicks(ctx context.Context, library string, present map[string]bool, complete bool,
	now time.Time, lim ChartPicksLimits,
) (CleanResult, error) {
	var (
		res   CleanResult
		err   error
		batch = max(lim.Batch, 1)
	)

	if res.ClockBack, err = d.clampChartPicks(ctx, now, batch); err != nil {
		return res, err
	}

	if !res.ClockBack {
		res.Unused, err = d.batchChartPicks(ctx, batch, `DELETE FROM chart_picks`,
			`last_used <= ?`, now.Add(-lim.Unused).UnixMilli())
		if err != nil {
			return res, err
		}
	}

	if complete {
		if complete, err = d.anyChartPicksPresent(ctx, library, present, batch); err != nil {
			return res, err
		}
	}

	if !complete {
		res.Skipped = true

		return res, nil
	}

	if res.Marked, res.Returned, err = d.markGoneChartPicks(ctx, library, present, now, batch); err != nil || res.ClockBack {
		return res, err
	}

	res.Gone, err = d.batchChartPicks(ctx, batch, `DELETE FROM chart_picks`,
		`library = ? AND gone_since != 0 AND gone_since <= ?`, library, now.Add(-lim.Gone).UnixMilli())

	return res, err
}

// clampChartPicks sets last-used and gone times after now to now and
// reports whether there were any.
func (d *DB) clampChartPicks(ctx context.Context, now time.Time, batch int) (bool, error) {
	ms := now.UnixMilli()

	n, err := d.batchChartPicks(ctx, batch,
		`UPDATE chart_picks SET last_used = min(last_used, ?), gone_since = min(gone_since, ?)`,
		`last_used > ? OR gone_since > ?`, ms, ms, ms, ms)

	return n > 0, err
}

// batchChartPicks runs head (a DELETE or UPDATE of chart_picks) on the
// records matching where, batch rows per statement (each its own
// transaction), until fewer than batch match; it returns how many rows
// it changed. args fill head's placeholders, then where's; where must
// stop matching a row once head has changed it.
func (d *DB) batchChartPicks(ctx context.Context, batch int, head, where string, args ...any) (int, error) {
	q := head + ` WHERE rowid IN (SELECT rowid FROM chart_picks WHERE ` + where + ` LIMIT ?)` //nolint:gosec // head and where are constants of this file
	args = append(args, batch)
	total := 0

	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}

		res, err := d.db.ExecContext(ctx, q, args...)
		if err != nil {
			return total, fmt.Errorf("store: clean chart picks: %w", err)
		}

		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("store: clean chart picks: %w", err)
		}

		total += int(n)
		if n < int64(batch) {
			return total, nil
		}
	}
}

// anyChartPicksPresent reports whether library has no records or one of
// them is in present, paging through its file IDs batch rows at a time
// and stopping at the first one found.
func (d *DB) anyChartPicksPresent(ctx context.Context, library string, present map[string]bool, batch int) (bool, error) {
	after := ""

	for {
		page, err := d.goneMarks(ctx, library, after, batch)
		if err != nil {
			return false, err
		}

		if after == "" && len(page) == 0 {
			return true, nil // no records: nothing to protect
		}

		for _, m := range page {
			if present[m.fileID] {
				return true, nil
			}
		}

		if len(page) < batch {
			return false, nil
		}

		after = page[len(page)-1].fileID
	}
}

// markGoneChartPicks pages through library's records by file ID, batch
// rows per transaction: it marks those not in present as gone since now
// (unless already marked) and clears the mark of those present.
func (d *DB) markGoneChartPicks(ctx context.Context, library string, present map[string]bool, now time.Time,
	batch int,
) (marked, returned int, err error) {
	after := ""

	for {
		page, err := d.goneMarks(ctx, library, after, batch)
		if err != nil || len(page) == 0 {
			return marked, returned, err
		}

		m, r, err := d.applyGoneMarks(ctx, page, present, now)
		marked, returned = marked+m, returned+r

		if err != nil || len(page) < batch {
			return marked, returned, err
		}

		after = page[len(page)-1].fileID
	}
}

type goneMark struct {
	fileID string
	gone   bool
}

func (d *DB) goneMarks(ctx context.Context, library, after string, batch int) ([]goneMark, error) {
	rows, err := d.db.QueryContext(ctx, `
		SELECT file_id, gone_since != 0 FROM chart_picks
		WHERE library = ? AND file_id > ? ORDER BY file_id LIMIT ?`, library, after, batch)
	if err != nil {
		return nil, fmt.Errorf("store: clean chart picks: %w", err)
	}
	defer rows.Close()

	var out []goneMark

	for rows.Next() {
		var m goneMark
		if err := rows.Scan(&m.fileID, &m.gone); err != nil {
			return nil, fmt.Errorf("store: clean chart picks: %w", err)
		}

		out = append(out, m)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: clean chart picks: %w", err)
	}

	return out, nil
}

// applyGoneMarks updates one page of gone marks in one transaction. A
// record is marked only while it is unmarked and was last used before
// now (the time the cleanup started): one saved or touched during the
// pass, as the writer runs beside it, is in use and stays unmarked.
func (d *DB) applyGoneMarks(ctx context.Context, page []goneMark, present map[string]bool, now time.Time,
) (marked, returned int, err error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("store: clean chart picks: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	ms := now.UnixMilli()

	for _, m := range page {
		var (
			q    string
			args []any
			n    *int
		)

		switch in := present[m.fileID]; {
		case !in && !m.gone:
			q, args, n = `UPDATE chart_picks SET gone_since = ? WHERE file_id = ? AND gone_since = 0 AND last_used < ?`,
				[]any{ms, m.fileID, ms}, &marked
		case in && m.gone:
			q, args, n = `UPDATE chart_picks SET gone_since = 0 WHERE file_id = ? AND gone_since != 0`, []any{m.fileID}, &returned
		default:
			continue
		}

		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return 0, 0, fmt.Errorf("store: clean chart picks: %w", err)
		}

		k, err := res.RowsAffected()
		if err != nil {
			return 0, 0, fmt.Errorf("store: clean chart picks: %w", err)
		}

		*n += int(k)
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("store: clean chart picks: %w", err)
	}

	return marked, returned, nil
}
