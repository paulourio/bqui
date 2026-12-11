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

	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/settings"
	"github.com/paulourio/bqui/internal/store"
)

// Usage tracking constants and bounds.
const (
	// DefaultSlotHourUSD is BigQuery Enterprise pay-as-you-go slot pricing.
	DefaultSlotHourUSD = store.DefaultSlotHourUSD
	// DefaultCurrencySymbol is written with costs and by the Currency
	// column format while [ui.usage] currency_symbol is unset.
	DefaultCurrencySymbol = colstyle.DefaultCurrencySymbol
	// UsageChartDays is the number of local calendar days shown in the usage bar chart.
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

// Pricing is how slot time is priced and shown: the price of one
// slot-hour and the currency symbol written with every amount. Both are in
// the currency the user chose; nothing is converted.
type Pricing struct {
	PerSlotHour float64 // 0 hides slot-time costs
	Symbol      string  // "$", "R$", "EUR"
}

// DefaultPricing is BigQuery Enterprise pay-as-you-go, in dollars.
func DefaultPricing() Pricing {
	return Pricing{PerSlotHour: DefaultSlotHourUSD, Symbol: DefaultCurrencySymbol}
}

// ReadPricing reads [ui.usage] price_per_slot_hour from the user file's
// [ui] table and pairs it with symbol, the user file's [cost]
// currency_symbol (ReadUserCurrencySymbol). A missing or invalid price
// keeps its default; an invalid one adds a warning.
func ReadPricing(ui map[string]any, symbol string) (Pricing, []string) {
	values, warnings := settings.ReadUI(ui, "usage")
	p := Pricing{PerSlotHour: DefaultSlotHourUSD, Symbol: symbol}

	if f, ok := values["price_per_slot_hour"].(float64); ok {
		p.PerSlotHour = f
	}

	return p, warnings
}

// valid returns p with a negative, NaN or infinite price, and a symbol
// the Currency format refuses, replaced by their defaults.
func (p Pricing) valid() Pricing {
	if p.PerSlotHour < 0 || math.IsNaN(p.PerSlotHour) || math.IsInf(p.PerSlotHour, 0) {
		p.PerSlotHour = DefaultSlotHourUSD
	}

	if numfmt.Currency(p.Symbol).Validate() != nil {
		p.Symbol = DefaultCurrencySymbol
	}

	return p
}

// Shown reports whether slot time is priced: a finite price above 0.
func (p Pricing) Shown() bool { return p.PerSlotHour > 0 && !math.IsInf(p.PerSlotHour, 0) }

// SlotHours converts slot milliseconds to slot-hours.
func SlotHours(slotMs int64) float64 {
	if slotMs <= 0 {
		return 0
	}

	return float64(slotMs) / msPerSlotHour
}

// Cost prices slotMs of slot time (0 when either is not above 0).
func (p Pricing) Cost(slotMs int64) float64 {
	if slotMs <= 0 || !p.Shown() {
		return 0
	}

	return SlotHours(slotMs) * p.PerSlotHour
}

// Format writes a non-negative amount for status bars and labels: "$0.42",
// "<$0.01", "$1235", or "EUR 0.42" for a letter code.
func (p Pricing) Format(amount float64) string {
	sym := p.prefix()

	switch {
	case amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0):
		return sym + "0.00"
	case amount < 0.005:
		return "<" + sym + "0.01"
	case amount >= 1000:
		return sym + strconv.FormatFloat(amount, 'f', 0, 64)
	default:
		return sym + strconv.FormatFloat(amount, 'f', 2, 64)
	}
}

// Rate writes the price of one slot-hour: "$0.06/slot-h".
func (p Pricing) Rate() string {
	return p.prefix() + strconv.FormatFloat(p.PerSlotHour, 'g', 4, 64) + "/slot-h"
}

// Tick writes a cost axis label of the usage chart: "$0", "$0.005",
// "$0.25", "$120".
func (p Pricing) Tick(v float64) string {
	sym := p.prefix()

	switch {
	case v == 0:
		return sym + "0"
	case v < 0.01:
		return sym + strconv.FormatFloat(v, 'f', 3, 64)
	case v >= 100:
		return sym + strconv.FormatFloat(v, 'f', 0, 64)
	default:
		return sym + strconv.FormatFloat(v, 'f', 2, 64)
	}
}

// prefix is the symbol written before an amount; a letter code gets a
// space, as numfmt writes it.
func (p Pricing) prefix() string {
	sym := p.Symbol
	if sym == "" {
		sym = DefaultCurrencySymbol
	}

	if numfmt.IsCode(sym) {
		return sym + " "
	}

	return sym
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

// SlotSecondUnit and SlotHourUnit are the units FormatSlotSeconds writes.
// Their hyphen is U+2011 (non-breaking), so a wrapping label never splits
// the unit.
const (
	SlotSecondUnit = "slot\u2011s"
	SlotHourUnit   = "slot\u2011h"
)

// FormatSlotSeconds formats a finished job's slot time in slot-seconds,
// rounded to what it shows: "<0.1 slot-s", "3.2 slot-s" below 9.95 s,
// "10 slot-s" and "1,250 slot-s" below an hour, then "2.50 slot-h". A
// no-break space joins the number and the unit.
func FormatSlotSeconds(slotMs int64) string {
	const sp = "\u00a0"

	tenths := (slotMs + 50) / 100
	secs := (slotMs + 500) / 1000

	switch {
	case slotMs < 50:
		return "<0.1" + sp + SlotSecondUnit
	case tenths < 100:
		return strconv.FormatFloat(float64(tenths)/10, 'f', 1, 64) + sp + SlotSecondUnit
	case secs < 3600:
		return Count(uint64(secs)) + sp + SlotSecondUnit
	default:
		return fmt.Sprintf("%.2f", SlotHours(slotMs)) + sp + SlotHourUnit
	}
}

// JobUsage returns a finished job's slot time and its cost as separate
// status parts, ["3.2 slot-s", "<$0.01"]. The cost is left out when no
// price is set, and both are when slotMs is not above 0.
func (p Pricing) JobUsage(slotMs int64) []string {
	if slotMs <= 0 {
		return nil
	}

	parts := []string{FormatSlotSeconds(slotMs)}
	if p.Shown() {
		parts = append(parts, p.Format(p.Cost(slotMs)))
	}

	return parts
}

// UsageScope selects which jobs the usage indicator and popover show.
type UsageScope int

const (
	// UsageScopeAll shows all of the signed-in user's BigQuery jobs in the
	// active billing project (the default).
	UsageScopeAll UsageScope = iota
	// UsageScopeBqui shows only jobs started by bqui (local tracker).
	UsageScopeBqui
)

// String returns the persisted key for s ("all" or "bqui").
func (s UsageScope) String() string {
	if s == UsageScopeBqui {
		return "bqui"
	}

	return "all"
}

// ParseUsageScope converts a persisted scope key back to a UsageScope,
// defaulting to UsageScopeAll for empty or unknown values.
func ParseUsageScope(s string) UsageScope {
	if s == "bqui" {
		return UsageScopeBqui
	}

	return UsageScopeAll
}

// UsageDayPoint is one local calendar day in the 30-day usage summary.
type UsageDayPoint struct {
	Day         string    // YYYY-MM-DD in the local zone
	Date        time.Time // local midnight that starts the day
	SlotMs      int64
	Jobs        int64
	BytesBilled int64
	Cost        float64 // in the summary's Pricing currency
}

// UsageSummary is a consistent snapshot of session, today (local) and 30-day
// usage. Costs are in Pricing's currency.
type UsageSummary struct {
	Scope     UsageScope
	Project   string    // billing project when Scope == UsageScopeAll
	Loading   bool      // true while a cold load or refresh is in flight
	SyncedAt  time.Time // last completed sync time (UTC; zero if never synced)
	Truncated bool      // true when sync hit the job cap; older days may be incomplete
	SyncError string    // last sync error summary (empty when healthy)

	Pricing          Pricing
	TodayDay         string
	TodaySlotMs      int64
	TodayJobs        int64
	TodayBytesBilled int64
	TodayCost        float64

	SessionSlotMs      int64
	SessionJobs        int64
	SessionBytesBilled int64
	SessionCost        float64

	Total30SlotMs      int64
	Total30Jobs        int64
	Total30BytesBilled int64
	Total30Cost        float64

	Days []UsageDayPoint // always UsageChartDays entries, oldest to newest
}

// StatusLabel is the concise text shown in the status bar usage segment.
func (s UsageSummary) StatusLabel() string {
	if !s.Pricing.Shown() {
		return "Today " + FormatSlotTime(s.TodaySlotMs)
	}

	return "Today " + s.Pricing.Format(s.TodayCost)
}

// ToolTip explains the status bar usage segment across today, session and 30 days.
func (s UsageSummary) ToolTip() string {
	if s.Scope == UsageScopeAll {
		return s.allJobsToolTip()
	}

	if !s.Pricing.Shown() {
		return fmt.Sprintf(
			"Today (slot time): %s · %d jobs\nSession: %s · %d jobs\nLast %d days: %s · %d jobs\nClick for 30-day usage chart.",
			FormatSlotTime(s.TodaySlotMs), s.TodayJobs,
			FormatSlotTime(s.SessionSlotMs), s.SessionJobs,
			len(s.Days), FormatSlotTime(s.Total30SlotMs), s.Total30Jobs,
		)
	}

	return fmt.Sprintf(
		"Today (slot time): %s (%s · %d jobs)\nSession: %s (%s · %d jobs)\nLast %d days: %s (%s · %d jobs)\nRate: %s · Click for 30-day chart.",
		s.Pricing.Format(s.TodayCost), FormatSlotTime(s.TodaySlotMs), s.TodayJobs,
		s.Pricing.Format(s.SessionCost), FormatSlotTime(s.SessionSlotMs), s.SessionJobs,
		len(s.Days), s.Pricing.Format(s.Total30Cost), FormatSlotTime(s.Total30SlotMs), s.Total30Jobs,
		s.Pricing.Rate(),
	)
}

func (s UsageSummary) allJobsToolTip() string {
	if s.Project == "" {
		return "All my jobs: choose a billing project in the status bar.\nClick for 30-day usage chart."
	}

	head := "All my jobs in " + s.Project + " (slot time)"

	var body string
	if !s.Pricing.Shown() {
		body = fmt.Sprintf(
			"%s\nToday: %s · %d jobs\nLast %d days: %s · %d jobs",
			head,
			FormatSlotTime(s.TodaySlotMs), s.TodayJobs,
			len(s.Days), FormatSlotTime(s.Total30SlotMs), s.Total30Jobs,
		)
	} else {
		body = fmt.Sprintf(
			"%s\nToday: %s (%s · %d jobs)\nLast %d days: %s (%s · %d jobs)\nRate: %s",
			head,
			s.Pricing.Format(s.TodayCost), FormatSlotTime(s.TodaySlotMs), s.TodayJobs,
			len(s.Days), s.Pricing.Format(s.Total30Cost), FormatSlotTime(s.Total30SlotMs), s.Total30Jobs,
			s.Pricing.Rate(),
		)
	}

	if status := s.SyncStatus(); status != "" {
		body += "\n" + status
	}

	return body + "\nClick for 30-day chart."
}

// SyncStatus returns a short human-readable status line for UsageScopeAll
// ("Syncing…", "Capped at newest jobs", "Sync failed: …", or "").
func (s UsageSummary) SyncStatus() string {
	if s.Scope != UsageScopeAll {
		return ""
	}

	switch {
	case s.Project == "":
		return "Choose a billing project"
	case s.Loading && s.SyncedAt.IsZero():
		return "Loading past 30 days…"
	case s.Loading:
		return "Refreshing…"
	case s.SyncError != "":
		return "Sync failed: " + s.SyncError
	case s.Truncated:
		return fmt.Sprintf("Capped at %s newest jobs", CountInt(MaxUserUsageColdJobs()))
	default:
		return ""
	}
}

type usageWrite struct {
	at          time.Time
	jobKey      string
	slotMs      int64
	bytesBilled int64
}

// UsageTracker accumulates query slot-time usage for the current session and
// per local calendar day, persisting daily totals in store.DB off the caller's
// goroutine. All methods are safe for concurrent use.
type UsageTracker struct {
	db   *store.DB
	log  *slog.Logger
	now  func() time.Time
	zone *time.Location // whose calendar days bucket usage (time.Local)

	mu      sync.Mutex
	pricing Pricing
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
// loads the last UsageChartDays local days when db is non-nil.
func NewUsageTracker(db *store.DB, log *slog.Logger) *UsageTracker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	t := &UsageTracker{
		db:      db,
		log:     log,
		now:     time.Now,
		zone:    time.Local,
		pricing: DefaultPricing(),
		byDay:   make(map[string]store.DailyUsage, UsageChartDays),
		seen:    make(map[string]struct{}),
	}

	if db != nil {
		t.reload()
	}

	return t
}

// DB returns the underlying store.DB (nil if in-memory only).
func (t *UsageTracker) DB() *store.DB { return t.db }

// SetPricing updates the price per slot-hour and currency symbol; an
// invalid price or symbol falls back to its default.
func (t *UsageTracker) SetPricing(p Pricing) {
	t.mu.Lock()
	t.pricing = p.valid()
	t.mu.Unlock()
}

// Pricing returns the active price per slot-hour and currency symbol.
func (t *UsageTracker) Pricing() Pricing {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.pricing
}

// reload reads the last UsageChartDays local days from SQLite into memory.
func (t *UsageTracker) reload() {
	if t.db == nil {
		return
	}

	from, to := usageWindow(t.now(), t.zone)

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

	day := store.UsageDay(at, t.zone)
	cur := t.byDay[day]
	cur.Day = day
	cur.SlotMs += slotMs
	cur.Jobs++
	cur.BytesBilled += bytesBilled
	t.byDay[day] = cur
	t.pruneMemoryLocked(at)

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

func (t *UsageTracker) pruneMemoryLocked(now time.Time) {
	cutoff := store.UsageDay(now.In(t.zone).AddDate(0, 0, -(UsageChartDays+7)), t.zone)
	for d := range t.byDay {
		if d < cutoff {
			delete(t.byDay, d)
		}
	}
}

// usageToday returns the midnight in zone that starts now's calendar day:
// usage days, Today included, follow the local calendar.
func usageToday(now time.Time, zone *time.Location) time.Time {
	n := now.In(zone)

	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, zone)
}

// usageWindow returns the first and last day keys of the UsageChartDays
// calendar days in zone that end with now's day.
func usageWindow(now time.Time, zone *time.Location) (from, to string) {
	today := usageToday(now, zone)

	return store.UsageDay(today.AddDate(0, 0, -(UsageChartDays-1)), zone), store.UsageDay(today, zone)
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
		recorded, err := t.db.RecordUsage(ctx, w.at, t.zone, w.jobKey, w.slotMs, w.bytesBilled)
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

// Summary returns the current session, today (local) and 30-day usage series
// priced at the active slot-hour rate. Days with no jobs are filled with 0.
func (t *UsageTracker) Summary() UsageSummary {
	t.mu.Lock()
	defer t.mu.Unlock()

	today := usageToday(t.now(), t.zone)
	todayKey := store.UsageDay(today, t.zone)
	price := t.pricing

	days := make([]UsageDayPoint, UsageChartDays)

	var totalSlotMs, totalJobs, totalBytes int64

	for i := range UsageChartDays {
		dt := today.AddDate(0, 0, -(UsageChartDays - 1 - i))
		key := store.UsageDay(dt, t.zone)
		u := t.byDay[key]
		days[i] = UsageDayPoint{
			Day:         key,
			Date:        dt,
			SlotMs:      u.SlotMs,
			Jobs:        u.Jobs,
			BytesBilled: u.BytesBilled,
			Cost:        price.Cost(u.SlotMs),
		}
		totalSlotMs += u.SlotMs
		totalJobs += u.Jobs
		totalBytes += u.BytesBilled
	}

	tod := t.byDay[todayKey]

	return UsageSummary{
		Scope:              UsageScopeBqui,
		Pricing:            price,
		TodayDay:           todayKey,
		TodaySlotMs:        tod.SlotMs,
		TodayJobs:          tod.Jobs,
		TodayBytesBilled:   tod.BytesBilled,
		TodayCost:          price.Cost(tod.SlotMs),
		SessionSlotMs:      t.sessionSlotMs,
		SessionJobs:        t.sessionJobs,
		SessionBytesBilled: t.sessionBytesBilled,
		SessionCost:        price.Cost(t.sessionSlotMs),
		Total30SlotMs:      totalSlotMs,
		Total30Jobs:        totalJobs,
		Total30BytesBilled: totalBytes,
		Total30Cost:        price.Cost(totalSlotMs),
		Days:               days,
	}
}
