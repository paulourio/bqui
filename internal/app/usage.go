package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/settings"
	"github.com/paulourio/bqui/internal/store"
)

// Usage tracking constants and bounds.
const (
	// DefaultSlotHourUSD is BigQuery Enterprise pay-as-you-go slot pricing.
	DefaultSlotHourUSD = store.DefaultSlotHourUSD
	// UsageChartDays is the number of UTC days shown in the usage bar chart.
	UsageChartDays = 30
	// msPerSlotHour converts slot milliseconds to slot-hours.
	msPerSlotHour = 3_600_000.0
	// maxUsageWrites caps queued DB writes; beyond it writes are dropped with a warning.
	maxUsageWrites = 64
	// maxSeenUsageJobs caps the in-memory session dedup set.
	maxSeenUsageJobs = 10_000
	// usageDBTimeout bounds one SQLite usage read or write.
	usageDBTimeout = 5 * time.Second
)

// SlotHourPrice reads [ui.usage] price_per_slot_hour from the user file's [ui]
// table. A missing or invalid value returns DefaultSlotHourUSD.
func SlotHourPrice(ui map[string]any) (usd float64, warnings []string) {
	values, warnings := settings.ReadUI(ui, "usage")

	if f, ok := values["price_per_slot_hour"].(float64); ok {
		return f, warnings
	}

	return DefaultSlotHourUSD, warnings
}

// SlotHours converts slot milliseconds to slot-hours.
func SlotHours(slotMs int64) float64 {
	if slotMs <= 0 {
		return 0
	}

	return float64(slotMs) / msPerSlotHour
}

// SlotCostUSD prices slotMs at pricePerSlotHour USD per slot-hour.
func SlotCostUSD(slotMs int64, pricePerSlotHour float64) float64 {
	if slotMs <= 0 || pricePerSlotHour <= 0 || math.IsNaN(pricePerSlotHour) || math.IsInf(pricePerSlotHour, 0) {
		return 0
	}

	return SlotHours(slotMs) * pricePerSlotHour
}

// FormatUSD formats a non-negative USD amount cleanly for status bars and labels.
func FormatUSD(usd float64) string {
	if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return "$0.00"
	}

	if usd < 0.005 {
		return "<$0.01"
	}

	if usd >= 1000 {
		return fmt.Sprintf("$%.0f", usd)
	}

	return fmt.Sprintf("$%.2f", usd)
}

// FormatSlotTime formats total slot milliseconds concisely.
func FormatSlotTime(slotMs int64) string {
	if slotMs <= 0 {
		return "0 ms"
	}

	if slotMs < 1000 {
		return strconv.FormatInt(slotMs, 10) + " ms"
	}

	secs := float64(slotMs) / 1000.0
	if secs < 60 {
		return fmt.Sprintf("%.1f s", secs)
	}

	if secs < 3600 {
		mins := int(secs) / 60
		rem := int(secs) % 60

		return fmt.Sprintf("%dm %02ds", mins, rem)
	}

	return fmt.Sprintf("%.2f slot-h", SlotHours(slotMs))
}

// FormatJobSlotCost returns the finished job's slot-time cost label ("" when
// slotMs <= 0 or price <= 0).
func FormatJobSlotCost(slotMs int64, pricePerSlotHour float64) string {
	if slotMs <= 0 || pricePerSlotHour <= 0 || math.IsNaN(pricePerSlotHour) || math.IsInf(pricePerSlotHour, 0) {
		return ""
	}

	return FormatUSD(SlotCostUSD(slotMs, pricePerSlotHour)) + " slot"
}

// UsageDayPoint is one UTC day in the 30-day usage summary.
type UsageDayPoint struct {
	Day         string // YYYY-MM-DD (UTC)
	Date        time.Time
	SlotMs      int64
	Jobs        int64
	BytesBilled int64
	CostUSD     float64
}

// UsageSummary is a consistent snapshot of session, today (UTC) and 30-day usage.
type UsageSummary struct {
	PricePerSlotHour float64
	TodayDay         string
	TodaySlotMs      int64
	TodayJobs        int64
	TodayBytesBilled int64
	TodayCostUSD     float64

	SessionSlotMs      int64
	SessionJobs        int64
	SessionBytesBilled int64
	SessionCostUSD     float64

	Total30SlotMs      int64
	Total30Jobs        int64
	Total30BytesBilled int64
	Total30CostUSD     float64

	Days []UsageDayPoint // always UsageChartDays entries, oldest to newest
}

// StatusLabel is the concise text shown in the status bar usage segment.
func (s UsageSummary) StatusLabel() string {
	if s.PricePerSlotHour <= 0 {
		return "Today " + FormatSlotTime(s.TodaySlotMs)
	}

	return "Today " + FormatUSD(s.TodayCostUSD)
}

// ToolTip explains the status bar usage segment across today, session and 30 days.
func (s UsageSummary) ToolTip() string {
	if s.PricePerSlotHour <= 0 {
		return fmt.Sprintf(
			"Today (UTC, slot time): %s · %d jobs\nSession: %s · %d jobs\nLast %d days: %s · %d jobs\nClick for 30-day usage chart.",
			FormatSlotTime(s.TodaySlotMs), s.TodayJobs,
			FormatSlotTime(s.SessionSlotMs), s.SessionJobs,
			len(s.Days), FormatSlotTime(s.Total30SlotMs), s.Total30Jobs,
		)
	}

	return fmt.Sprintf(
		"Today (UTC, slot time): %s (%s · %d jobs)\nSession: %s (%s · %d jobs)\nLast %d days: %s (%s · %d jobs)\nRate: $%.4g/slot-h · Click for 30-day chart.",
		FormatUSD(s.TodayCostUSD), FormatSlotTime(s.TodaySlotMs), s.TodayJobs,
		FormatUSD(s.SessionCostUSD), FormatSlotTime(s.SessionSlotMs), s.SessionJobs,
		len(s.Days), FormatUSD(s.Total30CostUSD), FormatSlotTime(s.Total30SlotMs), s.Total30Jobs,
		s.PricePerSlotHour,
	)
}

type usageWrite struct {
	at          time.Time
	jobKey      string
	slotMs      int64
	bytesBilled int64
}

// UsageTracker accumulates query slot-time usage for the current session and
// per UTC calendar day, persisting daily totals in store.DB off the caller's
// goroutine. All methods are safe for concurrent use.
type UsageTracker struct {
	db  *store.DB
	log *slog.Logger
	now func() time.Time

	mu      sync.Mutex
	price   float64
	byDay   map[string]store.DailyUsage
	seen    map[string]struct{}
	seenOrd []string

	sessionSlotMs      int64
	sessionJobs        int64
	sessionBytesBilled int64

	queue   []usageWrite
	pending int
	done    chan struct{}
}

// NewUsageTracker creates a tracker backed by db (nil: in-memory only) and
// loads the last UsageChartDays UTC days when db is non-nil.
func NewUsageTracker(db *store.DB, log *slog.Logger) *UsageTracker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	t := &UsageTracker{
		db:    db,
		log:   log,
		now:   time.Now,
		price: DefaultSlotHourUSD,
		byDay: make(map[string]store.DailyUsage, UsageChartDays),
		seen:  make(map[string]struct{}),
	}

	if db != nil {
		t.reload()
	}

	return t
}

// SetPricePerSlotHour updates the configured USD per slot-hour.
func (t *UsageTracker) SetPricePerSlotHour(usd float64) {
	if usd < 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		usd = DefaultSlotHourUSD
	}

	t.mu.Lock()
	t.price = usd
	t.mu.Unlock()
}

// PricePerSlotHour returns the active USD per slot-hour.
func (t *UsageTracker) PricePerSlotHour() float64 {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.price
}

// reload reads the last UsageChartDays UTC days from SQLite into memory.
func (t *UsageTracker) reload() {
	if t.db == nil {
		return
	}

	now := t.now().UTC()
	from := store.UsageDay(now.AddDate(0, 0, -(UsageChartDays - 1)))
	to := store.UsageDay(now)

	ctx, cancel := context.WithTimeout(context.Background(), usageDBTimeout)
	defer cancel()

	rows, err := t.db.UsageRange(ctx, from, to)
	if err != nil {
		t.log.Warn("usage: load daily totals", "err", err)

		return
	}

	t.mu.Lock()
	for _, r := range rows {
		t.byDay[r.Day] = r
	}
	t.mu.Unlock()
}

// Record counts one finished run if bqui started it (RunKindQuery, or a
// RunKindPreview that ran a BigQuery query). Failed and cancelled runs count
// too; results opened from History (RunKindJob) and EndSessionSQL do not.
// Each job is counted at most once. It returns true if the run was newly
// counted.
func (t *UsageTracker) Record(snap RunSnapshot) bool {
	if snap.State != RunDone && snap.State != RunFailed && snap.State != RunCancelled {
		return false
	}

	if snap.Kind == RunKindJob || snap.SQL == EndSessionSQL {
		return false
	}

	slotMs := snapshotSlotMs(snap)
	bytesBilled := snapshotBytesBilled(snap)

	// Storage Read previews do not run a BigQuery query job.
	if snap.Kind == RunKindPreview && snap.Job == nil && slotMs == 0 && bytesBilled == 0 {
		return false
	}

	at := snap.Started
	if at.IsZero() {
		at = t.now()
	}

	jobKey, persistKey := usageJobKeys(snap, at)

	t.mu.Lock()
	if _, dup := t.seen[jobKey]; dup {
		t.mu.Unlock()

		return false
	}

	t.rememberLocked(jobKey)

	day := store.UsageDay(at)
	cur := t.byDay[day]
	cur.Day = day
	cur.SlotMs += slotMs
	cur.Jobs++
	cur.BytesBilled += bytesBilled
	t.byDay[day] = cur
	t.pruneMemoryLocked(at.UTC())

	t.sessionSlotMs += slotMs
	t.sessionJobs++
	t.sessionBytesBilled += bytesBilled

	t.enqueueLocked(usageWrite{at: at, jobKey: persistKey, slotMs: slotMs, bytesBilled: bytesBilled})
	t.mu.Unlock()

	return true
}

func snapshotSlotMs(snap RunSnapshot) int64 {
	s := snap.SlotMs
	if s == 0 && snap.Result != nil {
		s = snap.Result.SlotMs
	}

	if s == 0 && snap.JobDetails != nil && snap.JobDetails.Statistics != nil {
		s = snap.JobDetails.Statistics.TotalSlotMs
	}

	return max(s, 0)
}

func snapshotBytesBilled(snap RunSnapshot) int64 {
	var b int64
	if snap.Result != nil {
		b = snap.Result.BytesBilled
	}

	if b == 0 && snap.JobDetails != nil && snap.JobDetails.Statistics != nil && snap.JobDetails.Statistics.Query != nil {
		b = snap.JobDetails.Statistics.Query.TotalBytesBilled
	}

	return max(b, 0)
}

func usageJobKeys(snap RunSnapshot, at time.Time) (memKey, persistKey string) {
	if snap.Job != nil && snap.Job.JobID != "" {
		k := snap.Job.Project + ":" + snap.Job.Location + "." + snap.Job.JobID

		return k, k
	}

	// Jobless queries (JOB_CREATION_OPTIONAL) or early failures have no
	// BigQuery job ID; dedup in memory by run ID + start timestamp.
	return fmt.Sprintf("local:%d:%d", snap.ID, at.UTC().UnixNano()), ""
}

func (t *UsageTracker) rememberLocked(key string) {
	if len(t.seenOrd) >= maxSeenUsageJobs {
		delete(t.seen, t.seenOrd[0])
		t.seenOrd = t.seenOrd[1:]
	}

	t.seen[key] = struct{}{}
	t.seenOrd = append(t.seenOrd, key)
}

func (t *UsageTracker) pruneMemoryLocked(nowUTC time.Time) {
	cutoff := store.UsageDay(nowUTC.AddDate(0, 0, -(UsageChartDays + 7)))
	for d := range t.byDay {
		if d < cutoff {
			delete(t.byDay, d)
		}
	}
}

func (t *UsageTracker) enqueueLocked(w usageWrite) {
	if t.db == nil {
		return
	}

	if t.pending >= maxUsageWrites {
		t.log.Warn("usage: write queue full; dropping usage update", "limit", maxUsageWrites)

		return
	}

	t.queue = append(t.queue, w)
	t.pending++

	if t.done == nil {
		t.done = make(chan struct{})
		go t.drain(t.done)
	}
}

func (t *UsageTracker) drain(done chan struct{}) {
	for {
		t.mu.Lock()
		if len(t.queue) == 0 {
			t.done = nil
			t.mu.Unlock()
			close(done)

			return
		}

		w := t.queue[0]
		t.queue = t.queue[1:]
		t.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), usageDBTimeout)
		recorded, err := t.db.RecordUsage(ctx, w.at, w.jobKey, w.slotMs, w.bytesBilled)
		cancel()

		if err != nil && !errors.Is(err, context.Canceled) {
			t.log.Warn("usage: persist daily usage", "err", err)
		} else if err == nil && !recorded && w.jobKey != "" {
			// The job was already counted in an earlier process launch;
			// reload from SQLite so in-memory totals match the database.
			t.reload()
		}

		t.mu.Lock()
		t.pending--
		t.mu.Unlock()
	}
}

// Wait blocks up to d for queued SQLite usage writes to finish (quit, tests).
func (t *UsageTracker) Wait(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	for {
		t.mu.Lock()
		done := t.done
		t.mu.Unlock()

		if done == nil {
			return true
		}

		select {
		case <-done:
		case <-timer.C:
			return false
		}
	}
}

// Summary returns the current session, today (UTC) and 30-day usage series
// priced at the active slot-hour rate. Days with no jobs are filled with 0.
func (t *UsageTracker) Summary() UsageSummary {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	todayKey := store.UsageDay(today)
	price := t.price

	days := make([]UsageDayPoint, UsageChartDays)

	var totalSlotMs, totalJobs, totalBytes int64

	for i := range UsageChartDays {
		dt := today.AddDate(0, 0, -(UsageChartDays - 1 - i))
		key := store.UsageDay(dt)
		u := t.byDay[key]
		days[i] = UsageDayPoint{
			Day:         key,
			Date:        dt,
			SlotMs:      u.SlotMs,
			Jobs:        u.Jobs,
			BytesBilled: u.BytesBilled,
			CostUSD:     SlotCostUSD(u.SlotMs, price),
		}
		totalSlotMs += u.SlotMs
		totalJobs += u.Jobs
		totalBytes += u.BytesBilled
	}

	tod := t.byDay[todayKey]

	return UsageSummary{
		PricePerSlotHour:   price,
		TodayDay:           todayKey,
		TodaySlotMs:        tod.SlotMs,
		TodayJobs:          tod.Jobs,
		TodayBytesBilled:   tod.BytesBilled,
		TodayCostUSD:       SlotCostUSD(tod.SlotMs, price),
		SessionSlotMs:      t.sessionSlotMs,
		SessionJobs:        t.sessionJobs,
		SessionBytesBilled: t.sessionBytesBilled,
		SessionCostUSD:     SlotCostUSD(t.sessionSlotMs, price),
		Total30SlotMs:      totalSlotMs,
		Total30Jobs:        totalJobs,
		Total30BytesBilled: totalBytes,
		Total30CostUSD:     SlotCostUSD(totalSlotMs, price),
		Days:               days,
	}
}
