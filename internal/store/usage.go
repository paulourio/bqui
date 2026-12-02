package store

import (
	"context"
	"fmt"
	"time"
)

// Daily usage limits and pricing defaults.
const (
	// UsageRetentionDays is how many UTC days of daily usage totals are kept;
	// older days (and their job dedup keys) are pruned automatically.
	UsageRetentionDays = 400
	// MaxUsageDays caps the rows returned by UsageRange.
	MaxUsageDays = UsageRetentionDays
	// UsageDayLayout is the canonical UTC day key (YYYY-MM-DD).
	UsageDayLayout = "2006-01-02"
	// DefaultSlotHourUSD is BigQuery Enterprise edition pay-as-you-go slot
	// pricing (USD per slot-hour).
	DefaultSlotHourUSD = 0.06
	// MaxSlotHourUSD caps [ui.usage] price_per_slot_hour, in any currency.
	MaxSlotHourUSD = 1000.0
)

// DailyUsage is the accumulated query usage for one UTC calendar day.
type DailyUsage struct {
	Day         string // YYYY-MM-DD in UTC
	SlotMs      int64
	Jobs        int64
	BytesBilled int64
}

// UsageDay formats t as a UTC calendar day key (YYYY-MM-DD).
func UsageDay(t time.Time) string {
	return t.UTC().Format(UsageDayLayout)
}

// RecordUsage records one finished job's usage under at's UTC day and prunes
// records older than UsageRetentionDays before at. When jobKey is non-empty,
// it deduplicates so the same job is never counted twice even across restarts;
// recorded is false if jobKey was already recorded. Negative slotMs or
// bytesBilled values are clamped to 0.
func (d *DB) RecordUsage(ctx context.Context, at time.Time, jobKey string, slotMs, bytesBilled int64) (recorded bool, err error) {
	day := UsageDay(at)
	cutoff := UsageDay(at.UTC().AddDate(0, 0, -UsageRetentionDays))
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
// cutoffDay (YYYY-MM-DD in UTC).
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
