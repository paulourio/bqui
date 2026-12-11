package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Daily usage limits and pricing defaults.
const (
	// UsageRetentionDays is how many days of daily usage totals are kept;
	// older days (and their job dedup keys) are pruned automatically.
	UsageRetentionDays = 400
	// UserUsageJobRetentionDays is how many days of per-job rows are kept
	// for user-wide usage deduplication and running-job updates.
	UserUsageJobRetentionDays = 37
	// MaxUsageDays caps the rows returned by UsageRange.
	MaxUsageDays = UsageRetentionDays
	// UsageDayLayout is the day key format (YYYY-MM-DD).
	// Day keys are calendar days in the zone the caller passes; the app
	// passes the local zone, so "today" starts at local midnight.
	UsageDayLayout = "2006-01-02"
	// DefaultSlotHourUSD is BigQuery Enterprise edition pay-as-you-go slot
	// pricing (USD per slot-hour).
	DefaultSlotHourUSD = 0.06
	// MaxSlotHourUSD caps [ui.usage] price_per_slot_hour, in any currency.
	MaxSlotHourUSD = 1000.0
)

// DailyUsage is the accumulated query usage for one calendar day.
type DailyUsage struct {
	Day         string // YYYY-MM-DD in the caller's zone
	SlotMs      int64
	Jobs        int64
	BytesBilled int64
}

// UsageDay formats t as the calendar day key (YYYY-MM-DD) of t in loc.
func UsageDay(t time.Time, loc *time.Location) string {
	return t.In(loc).Format(UsageDayLayout)
}

// RecordUsage records one finished job's usage under at's calendar day in loc and prunes
// records older than UsageRetentionDays before at. When jobKey is non-empty,
// it deduplicates so the same job is never counted twice even across restarts;
// recorded is false if jobKey was already recorded. Negative slotMs or
// bytesBilled values are clamped to 0.
func (d *DB) RecordUsage(ctx context.Context, at time.Time, loc *time.Location, jobKey string, slotMs, bytesBilled int64) (recorded bool, err error) {
	day := UsageDay(at, loc)
	cutoff := UsageDay(at.In(loc).AddDate(0, 0, -UsageRetentionDays), loc)
	slotMs = max(slotMs, 0)
	bytesBilled = max(bytesBilled, 0)

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: record usage: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if jobKey != "" {
		res, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO usage_jobs (job_key, day, recorded) VALUES (?, ?, ?)`,
			jobKey, day, at.UTC().UnixMilli())
		if err != nil {
			return false, fmt.Errorf("store: record usage job: %w", err)
		}

		n, err := res.RowsAffected()
		if err != nil {
			return false, fmt.Errorf("store: record usage job: %w", err)
		}

		if n == 0 {
			return false, nil
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO daily_usage (day, slot_ms, jobs, bytes_billed) VALUES (?, ?, 1, ?)
		ON CONFLICT(day) DO UPDATE SET
			slot_ms = slot_ms + excluded.slot_ms,
			jobs = jobs + 1,
			bytes_billed = bytes_billed + excluded.bytes_billed`,
		day, slotMs, bytesBilled); err != nil {
		return false, fmt.Errorf("store: record daily usage: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM daily_usage WHERE day < ?`, cutoff); err != nil {
		return false, fmt.Errorf("store: prune daily usage: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_jobs WHERE day < ?`, cutoff); err != nil {
		return false, fmt.Errorf("store: prune usage jobs: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: commit usage: %w", err)
	}

	return true, nil
}

// UsageRange returns stored daily usage rows for [fromDay, toDay] inclusive,
// ordered oldest to newest, bounded by MaxUsageDays. Missing days are omitted;
// callers fill zeros as needed.
func (d *DB) UsageRange(ctx context.Context, fromDay, toDay string) ([]DailyUsage, error) {
	rows, err := d.db.QueryContext(ctx, `
		SELECT day, slot_ms, jobs, bytes_billed
		FROM daily_usage
		WHERE day >= ? AND day <= ?
		ORDER BY day ASC
		LIMIT ?`,
		fromDay, toDay, MaxUsageDays)
	if err != nil {
		return nil, fmt.Errorf("store: usage range: %w", err)
	}
	defer rows.Close()

	var out []DailyUsage

	for rows.Next() {
		var u DailyUsage
		if err := rows.Scan(&u.Day, &u.SlotMs, &u.Jobs, &u.BytesBilled); err != nil {
			return nil, fmt.Errorf("store: usage range: %w", err)
		}

		out = append(out, u)
	}

	return out, rows.Err()
}

// PruneUsage deletes daily usage and dedup entries strictly older than
// cutoffDay (YYYY-MM-DD).
func (d *DB) PruneUsage(ctx context.Context, cutoffDay string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: prune usage: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM daily_usage WHERE day < ?`, cutoffDay); err != nil {
		return fmt.Errorf("store: prune daily usage: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_jobs WHERE day < ?`, cutoffDay); err != nil {
		return fmt.Errorf("store: prune usage jobs: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit prune usage: %w", err)
	}

	return nil
}

// UserUsageJob is one user-owned BigQuery job cached for user-wide usage
// estimation. Upserting the same (project, JobID) replaces its previous stats
// (e.g. when a running job finishes) without double-counting.
type UserUsageJob struct {
	JobID       string
	Created     time.Time
	SlotMs      int64
	BytesBilled int64
	Done        bool
}

// UserUsageSyncState describes how much of a project's user job history has
// been synced into SQLite.
type UserUsageSyncState struct {
	Project       string
	Watermark     time.Time // upper bound of the last completed sync (zero if never synced)
	ColdLoadedAt  time.Time // when the 30-day cold load last completed (zero if incomplete)
	Truncated     bool      // true if the cold load or refresh hit the page cap
	OldestPending time.Time // oldest unfinished job still tracked (zero if none)
}

// UserUsageSyncUpdate specifies optional sync metadata fields to advance in
// SaveUserUsage. Nil fields are left unchanged.
type UserUsageSyncUpdate struct {
	Watermark    *time.Time
	ColdLoadedAt *time.Time
	Truncated    *bool
}

// SaveUserUsage upserts jobs for project keyed by their calendar day in loc,
// recomputes the affected days in user_daily_usage, optionally updates sync
// metadata, and prunes expired rows.
func (d *DB) SaveUserUsage(ctx context.Context, project string, now time.Time, loc *time.Location, jobs []UserUsageJob, upd UserUsageSyncUpdate) error {
	if project == "" {
		return nil
	}

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: save user usage: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	touched := make(map[string]struct{})
	jobCutoff := UsageDay(now.In(loc).AddDate(0, 0, -UserUsageJobRetentionDays), loc)

	if len(jobs) > 0 {
		if err := upsertUserUsageJobsTx(ctx, tx, project, jobCutoff, loc, jobs, touched); err != nil {
			return err
		}
	}

	if err := recomputeUserDailyTx(ctx, tx, project, touched); err != nil {
		return err
	}

	if err := updateUserSyncTx(ctx, tx, project, upd); err != nil {
		return err
	}

	dailyCutoff := UsageDay(now.In(loc).AddDate(0, 0, -UsageRetentionDays), loc)
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_usage_jobs WHERE project = ? AND day < ?`, project, jobCutoff); err != nil {
		return fmt.Errorf("store: prune user usage jobs: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM user_daily_usage WHERE project = ? AND day < ?`, project, dailyCutoff); err != nil {
		return fmt.Errorf("store: prune user daily usage: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit user usage: %w", err)
	}

	return nil
}

func upsertUserUsageJobsTx(ctx context.Context, tx *sql.Tx, project, jobCutoff string, loc *time.Location, jobs []UserUsageJob, touched map[string]struct{}) error {
	findDay, err := tx.PrepareContext(ctx, `SELECT day FROM user_usage_jobs WHERE project = ? AND job_id = ?`)
	if err != nil {
		return fmt.Errorf("store: prepare user usage lookup: %w", err)
	}
	defer findDay.Close()

	upsert, err := tx.PrepareContext(ctx, `
		INSERT INTO user_usage_jobs (project, job_id, day, slot_ms, bytes_billed, done, created)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project, job_id) DO UPDATE SET
			day = excluded.day,
			slot_ms = excluded.slot_ms,
			bytes_billed = excluded.bytes_billed,
			done = excluded.done,
			created = excluded.created`)
	if err != nil {
		return fmt.Errorf("store: prepare user usage upsert: %w", err)
	}
	defer upsert.Close()

	for _, j := range jobs {
		if j.JobID == "" || j.Created.IsZero() {
			continue
		}

		day := UsageDay(j.Created, loc)
		if day < jobCutoff {
			continue
		}

		var oldDay string
		if err := findDay.QueryRowContext(ctx, project, j.JobID).Scan(&oldDay); err == nil && oldDay != "" && oldDay != day {
			touched[oldDay] = struct{}{}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: lookup user usage job: %w", err)
		}

		done := 0
		if j.Done {
			done = 1
		}

		if _, err := upsert.ExecContext(ctx, project, j.JobID, day, max(j.SlotMs, 0), max(j.BytesBilled, 0), done, j.Created.UTC().UnixMilli()); err != nil {
			return fmt.Errorf("store: upsert user usage job: %w", err)
		}

		touched[day] = struct{}{}
	}

	return nil
}

func recomputeUserDailyTx(ctx context.Context, tx *sql.Tx, project string, touched map[string]struct{}) error {
	for day := range touched {
		var slotMs, jobCount, bytesBilled int64
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(slot_ms), 0), COUNT(*), COALESCE(SUM(bytes_billed), 0)
			FROM user_usage_jobs WHERE project = ? AND day = ?`,
			project, day).Scan(&slotMs, &jobCount, &bytesBilled); err != nil {
			return fmt.Errorf("store: sum user daily usage: %w", err)
		}

		if jobCount == 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM user_daily_usage WHERE project = ? AND day = ?`, project, day); err != nil {
				return fmt.Errorf("store: delete empty user daily usage: %w", err)
			}

			continue
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO user_daily_usage (project, day, slot_ms, jobs, bytes_billed)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(project, day) DO UPDATE SET
				slot_ms = excluded.slot_ms,
				jobs = excluded.jobs,
				bytes_billed = excluded.bytes_billed`,
			project, day, slotMs, jobCount, bytesBilled); err != nil {
			return fmt.Errorf("store: upsert user daily usage: %w", err)
		}
	}

	return nil
}

// RekeyUserUsageDays moves every stored user job to its calendar day in loc
// and recomputes the daily totals of each day it leaves or joins. Jobs keyed
// in another zone (UTC before usage days followed the local zone, or the zone
// of an earlier launch) land on the right day. Daily totals older than the job
// retention keep their old keys: their jobs are gone. It returns how many jobs
// moved; with none to move it only reads.
func (d *DB) RekeyUserUsageDays(ctx context.Context, loc *time.Location) (moved int, err error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: rekey user usage: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	moves, err := userUsageMovesTx(ctx, tx, loc)
	if err != nil {
		return 0, err
	}

	if len(moves) == 0 {
		return 0, nil
	}

	touched := make(map[string]map[string]struct{})

	for _, m := range moves {
		if _, err := tx.ExecContext(ctx, `UPDATE user_usage_jobs SET day = ? WHERE project = ? AND job_id = ?`,
			m.to, m.project, m.jobID); err != nil {
			return 0, fmt.Errorf("store: rekey user usage job: %w", err)
		}

		if touched[m.project] == nil {
			touched[m.project] = make(map[string]struct{})
		}

		touched[m.project][m.from] = struct{}{}
		touched[m.project][m.to] = struct{}{}
	}

	for project, days := range touched {
		if err := recomputeUserDailyTx(ctx, tx, project, days); err != nil {
			return 0, err
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: commit rekey user usage: %w", err)
	}

	return len(moves), nil
}

// userUsageMove is one stored user job whose day key differs from its day in
// the zone being rekeyed to.
type userUsageMove struct{ project, jobID, from, to string }

func userUsageMovesTx(ctx context.Context, tx *sql.Tx, loc *time.Location) ([]userUsageMove, error) {
	rows, err := tx.QueryContext(ctx, `SELECT project, job_id, day, created FROM user_usage_jobs`)
	if err != nil {
		return nil, fmt.Errorf("store: rekey user usage: %w", err)
	}
	defer rows.Close()

	var moves []userUsageMove

	for rows.Next() {
		var (
			m       userUsageMove
			created int64
		)

		if err := rows.Scan(&m.project, &m.jobID, &m.from, &created); err != nil {
			return nil, fmt.Errorf("store: rekey user usage: %w", err)
		}

		m.to = UsageDay(time.UnixMilli(created), loc)
		if m.to != m.from {
			moves = append(moves, m)
		}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: rekey user usage: %w", err)
	}

	return moves, nil
}

func updateUserSyncTx(ctx context.Context, tx *sql.Tx, project string, upd UserUsageSyncUpdate) error {
	if upd.Watermark == nil && upd.ColdLoadedAt == nil && upd.Truncated == nil {
		return nil
	}

	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO user_usage_sync (project) VALUES (?)`, project); err != nil {
		return fmt.Errorf("store: init user usage sync: %w", err)
	}

	if upd.Watermark != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE user_usage_sync SET watermark_ms = ? WHERE project = ?`,
			upd.Watermark.UTC().UnixMilli(), project); err != nil {
			return fmt.Errorf("store: update user usage watermark: %w", err)
		}
	}

	if upd.ColdLoadedAt != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE user_usage_sync SET cold_loaded_at = ? WHERE project = ?`,
			upd.ColdLoadedAt.UTC().UnixMilli(), project); err != nil {
			return fmt.Errorf("store: update user usage cold load: %w", err)
		}
	}

	if upd.Truncated != nil {
		trunc := 0
		if *upd.Truncated {
			trunc = 1
		}

		if _, err := tx.ExecContext(ctx, `UPDATE user_usage_sync SET truncated = ? WHERE project = ?`,
			trunc, project); err != nil {
			return fmt.Errorf("store: update user usage truncated: %w", err)
		}
	}

	return nil
}

// UserUsageRange returns stored user-wide daily usage rows for project in
// [fromDay, toDay] inclusive, ordered oldest to newest, bounded by MaxUsageDays.
func (d *DB) UserUsageRange(ctx context.Context, project, fromDay, toDay string) ([]DailyUsage, error) {
	if project == "" {
		return nil, nil
	}

	rows, err := d.db.QueryContext(ctx, `
		SELECT day, slot_ms, jobs, bytes_billed
		FROM user_daily_usage
		WHERE project = ? AND day >= ? AND day <= ?
		ORDER BY day ASC
		LIMIT ?`,
		project, fromDay, toDay, MaxUsageDays)
	if err != nil {
		return nil, fmt.Errorf("store: user usage range: %w", err)
	}
	defer rows.Close()

	var out []DailyUsage

	for rows.Next() {
		var u DailyUsage
		if err := rows.Scan(&u.Day, &u.SlotMs, &u.Jobs, &u.BytesBilled); err != nil {
			return nil, fmt.Errorf("store: user usage range: %w", err)
		}

		out = append(out, u)
	}

	return out, rows.Err()
}

// UserUsageSyncState returns the stored sync watermark, cold-load state, and
// oldest unfinished job creation time for project.
func (d *DB) UserUsageSyncState(ctx context.Context, project string) (UserUsageSyncState, error) {
	st := UserUsageSyncState{Project: project}
	if project == "" {
		return st, nil
	}

	var watermarkMs, coldMs, trunc int64

	err := d.db.QueryRowContext(ctx, `
		SELECT watermark_ms, cold_loaded_at, truncated
		FROM user_usage_sync WHERE project = ?`, project).Scan(&watermarkMs, &coldMs, &trunc)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return st, fmt.Errorf("store: user usage sync state: %w", err)
	}

	if watermarkMs > 0 {
		st.Watermark = time.UnixMilli(watermarkMs).UTC()
	}

	if coldMs > 0 {
		st.ColdLoadedAt = time.UnixMilli(coldMs).UTC()
	}

	st.Truncated = trunc != 0

	var oldest sql.NullInt64
	if err := d.db.QueryRowContext(ctx, `
		SELECT MIN(created) FROM user_usage_jobs WHERE project = ? AND done = 0`, project).Scan(&oldest); err != nil {
		return st, fmt.Errorf("store: user usage oldest pending: %w", err)
	}

	if oldest.Valid && oldest.Int64 > 0 {
		st.OldestPending = time.UnixMilli(oldest.Int64).UTC()
	}

	return st, nil
}
