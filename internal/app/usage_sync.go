package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// User-wide usage sync constants and bounds.
const (
	// UserUsagePageSize is how many jobs each jobs.list call fetches. With
	// bq.UsageJobFields stripping SQL text and query plans, 500 jobs is ~100 KiB.
	UserUsagePageSize = 500
	// MaxUserUsageColdPages caps pages per 30-day cold load (10,000 jobs).
	MaxUserUsageColdPages = 20
	// MaxUserUsageRefreshPages caps pages per incremental refresh (2,500 jobs).
	MaxUserUsageRefreshPages = 5
	// UserUsageRefreshInterval is how often the background loop refreshes.
	UserUsageRefreshInterval = 5 * time.Minute
	// UserUsageOverlap backs MinCreation slightly behind the watermark to
	// absorb clock skew between the local machine and BigQuery.
	UserUsageOverlap = 2 * time.Minute
	// UserUsagePendingLookback caps how far back an unfinished job pulls
	// MinCreation during incremental refreshes.
	UserUsagePendingLookback = 24 * time.Hour
	// userUsagePageTimeout bounds a single jobs.list RPC.
	userUsagePageTimeout = 30 * time.Second
	// userUsageSyncTimeout bounds a full cold load or incremental refresh pass.
	userUsageSyncTimeout = 2 * time.Minute
)

// Package-level vars so tests can cross page/job caps cheaply.
var (
	userUsagePageSize        = UserUsagePageSize
	maxUserUsageColdPages    = MaxUserUsageColdPages
	maxUserUsageRefreshPages = MaxUserUsageRefreshPages
)

// MaxUserUsageColdJobs returns the maximum number of newest jobs fetched during
// a single cold load.
func MaxUserUsageColdJobs() int64 {
	return int64(userUsagePageSize) * int64(maxUserUsageColdPages)
}

type localUserUsageWrite struct {
	project string
	now     time.Time
	job     store.UserUsageJob
}

// UserUsage estimates all of the signed-in user's BigQuery job usage in the
// active billing project. Past days are cold-loaded once via jobs.list
// (allUsers=false) into SQLite, then incrementally refreshed on a schedule.
// All methods are safe for concurrent use.
type UserUsage struct {
	db       *store.DB
	jobs     JobsBackend
	log      *slog.Logger
	now      func() time.Time
	zone     *time.Location // whose calendar days bucket usage (time.Local)
	interval time.Duration
	onChange func()

	mu         sync.Mutex
	project    string
	pricing    Pricing
	byDay      map[string]store.DailyUsage
	state      store.UserUsageSyncState
	loading    bool
	syncedAt   time.Time
	syncErr    string
	gen        int
	passCancel context.CancelFunc

	// In-memory fallback when db == nil.
	memJobs map[string]map[string]store.UserUsageJob
	memSync map[string]store.UserUsageSyncState

	// Bounded local write queue for RecordLocal (never blocks the UI thread).
	localSeen    map[string]struct{}
	localSeenOrd []string
	localQueue   []localUserUsageWrite
	localPending int
	localDone    chan struct{}

	// Background sync loop lifecycle.
	loopMu  sync.Mutex
	started bool
	closed  bool
	cancel  context.CancelFunc
	wake    chan struct{}
	done    chan struct{}
}

// UserUsageOptions configures a UserUsage tracker.
type UserUsageOptions struct {
	DB       *store.DB
	Jobs     JobsBackend
	Project  string
	Pricing  Pricing
	Log      *slog.Logger
	Interval time.Duration // 0 uses UserUsageRefreshInterval
	OnChange func()        // called off the UI thread whenever the summary changes
}

// NewUserUsage creates a user-wide usage tracker. Call Start to begin the
// background cold load and periodic refresh loop, and Close to stop it.
func NewUserUsage(opts UserUsageOptions) *UserUsage {
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	interval := opts.Interval
	if interval <= 0 {
		interval = UserUsageRefreshInterval
	}

	pricing := opts.Pricing
	if pricing == (Pricing{}) {
		pricing = DefaultPricing()
	}

	u := &UserUsage{
		db:        opts.DB,
		jobs:      opts.Jobs,
		log:       log,
		now:       time.Now,
		zone:      time.Local,
		interval:  interval,
		onChange:  opts.OnChange,
		project:   opts.Project,
		pricing:   pricing.valid(),
		byDay:     make(map[string]store.DailyUsage, UsageChartDays),
		localSeen: make(map[string]struct{}),
		wake:      make(chan struct{}, 1),
	}

	if u.db == nil {
		u.memJobs = make(map[string]map[string]store.UserUsageJob)
		u.memSync = make(map[string]store.UserUsageSyncState)
	} else if u.project != "" {
		u.loadCacheSync(u.project, u.gen)
	}

	return u
}

// Start launches the background cold-load and periodic refresh loop if a
// JobsBackend was provided. Calling Start more than once is a no-op.
func (u *UserUsage) Start() {
	if u.jobs == nil {
		return
	}

	u.loopMu.Lock()
	if u.started || u.closed {
		u.loopMu.Unlock()

		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	u.started = true
	u.cancel = cancel
	u.done = make(chan struct{})
	u.loopMu.Unlock()

	go u.run(ctx)
}

// Close stops the background refresh loop and waits for any in-flight sync and
// queued local writes to finish.
func (u *UserUsage) Close() {
	u.loopMu.Lock()
	u.closed = true
	cancel := u.cancel
	done := u.done
	u.loopMu.Unlock()

	u.mu.Lock()
	u.gen++
	if u.passCancel != nil {
		u.passCancel()
		u.passCancel = nil
	}
	u.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if done != nil {
		<-done
	}

	u.WaitLocal(usageDBTimeout)
}

// SetPricing updates the slot-hour pricing used for Summary.
func (u *UserUsage) SetPricing(p Pricing) {
	u.mu.Lock()
	u.pricing = p.valid()
	u.mu.Unlock()
}

// Project returns the active billing project.
func (u *UserUsage) Project() string {
	u.mu.Lock()
	defer u.mu.Unlock()

	return u.project
}

// SetProject switches the active billing project, cancelling any in-flight sync
// for the old project, loading cached data for the new project, and triggering
// a cold load or incremental refresh.
func (u *UserUsage) SetProject(project string) {
	u.mu.Lock()
	if project == u.project {
		u.mu.Unlock()

		return
	}

	u.project = project
	u.gen++
	gen := u.gen
	u.byDay = make(map[string]store.DailyUsage, UsageChartDays)
	u.state = store.UserUsageSyncState{Project: project}
	u.loading = false
	u.syncedAt = time.Time{}
	u.syncErr = ""
	if u.passCancel != nil {
		u.passCancel()
		u.passCancel = nil
	}

	if u.db == nil {
		u.loadMemCacheLocked(project)
	}
	u.mu.Unlock()

	u.loopMu.Lock()
	started := u.started && !u.closed
	u.loopMu.Unlock()

	if !started && u.db != nil && project != "" {
		u.loadCacheSync(project, gen)
	}

	u.notify()

	if started && project != "" {
		u.signalWake()
	}
}

// RefreshNow schedules an immediate incremental refresh (or cold load if not
// yet cold-loaded) for the current project.
func (u *UserUsage) RefreshNow() {
	u.loopMu.Lock()
	started := u.started && !u.closed
	u.loopMu.Unlock()

	if started {
		u.signalWake()
	}
}

func (u *UserUsage) signalWake() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

// RecordLocal immediately incorporates a locally finished bqui BigQuery job
// into the project's user-wide usage so the status bar updates without waiting
// for the next jobs.list poll. The job is keyed by (project, jobID) so the
// next sync reconciles it without double-counting.
func (u *UserUsage) RecordLocal(snap RunSnapshot) bool {
	if snap.State != RunDone && snap.State != RunFailed && snap.State != RunCancelled {
		return false
	}

	if snap.Kind == RunKindJob || snap.SQL == EndSessionSQL {
		return false
	}

	if snap.Job == nil || snap.Job.JobID == "" || snap.Job.Project == "" {
		return false
	}

	at := snap.Started
	if at.IsZero() {
		at = u.now()
	}

	at = at.UTC()
	job := store.UserUsageJob{
		JobID:       snap.Job.JobID,
		Created:     at,
		SlotMs:      snapshotSlotMs(snap),
		BytesBilled: snapshotBytesBilled(snap),
		Done:        true,
	}

	key := snap.Job.Project + ":" + snap.Job.JobID

	u.mu.Lock()
	if _, dup := u.localSeen[key]; dup {
		u.mu.Unlock()

		return false
	}

	u.rememberLocalLocked(key)

	if u.db == nil {
		u.saveMemLocked(snap.Job.Project, at, []store.UserUsageJob{job}, store.UserUsageSyncUpdate{})
		if snap.Job.Project == u.project {
			u.loadMemCacheLocked(u.project)
		}
		u.mu.Unlock()

		return true
	}

	if snap.Job.Project == u.project {
		day := store.UsageDay(at, u.zone)
		cur := u.byDay[day]
		cur.Day = day
		cur.SlotMs += job.SlotMs
		cur.Jobs++
		cur.BytesBilled += job.BytesBilled
		u.byDay[day] = cur
	}

	u.enqueueLocalLocked(localUserUsageWrite{project: snap.Job.Project, now: at, job: job})
	u.mu.Unlock()

	return true
}

func (u *UserUsage) rememberLocalLocked(key string) {
	if len(u.localSeenOrd) >= maxSeenUsageJobs {
		delete(u.localSeen, u.localSeenOrd[0])
		u.localSeenOrd = u.localSeenOrd[1:]
	}

	u.localSeen[key] = struct{}{}
	u.localSeenOrd = append(u.localSeenOrd, key)
}

func (u *UserUsage) enqueueLocalLocked(w localUserUsageWrite) {
	if u.db == nil {
		return
	}

	if u.localPending >= maxUsageWrites {
		u.log.Warn("user usage: write queue full; dropping local usage update", "limit", maxUsageWrites)

		return
	}

	u.localQueue = append(u.localQueue, w)
	u.localPending++

	if u.localDone == nil {
		u.localDone = make(chan struct{})
		go u.drainLocal(u.localDone)
	}
}

func (u *UserUsage) drainLocal(done chan struct{}) {
	for {
		u.mu.Lock()
		if len(u.localQueue) == 0 {
			u.localDone = nil
			u.mu.Unlock()
			close(done)

			return
		}

		w := u.localQueue[0]
		u.localQueue = u.localQueue[1:]
		u.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), usageDBTimeout)
		err := u.db.SaveUserUsage(ctx, w.project, w.now, u.zone, []store.UserUsageJob{w.job}, store.UserUsageSyncUpdate{})
		cancel()

		if err != nil && !errors.Is(err, context.Canceled) {
			u.log.Warn("user usage: persist local job", "err", err)
		}

		u.mu.Lock()
		u.localPending--
		u.mu.Unlock()
	}
}

// WaitLocal blocks up to d for queued local job writes to persist to SQLite.
func (u *UserUsage) WaitLocal(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	for {
		u.mu.Lock()
		done := u.localDone
		u.mu.Unlock()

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

// Summary returns the current 30-day usage snapshot for the active billing
// project priced at the active slot-hour rate.
func (u *UserUsage) Summary() UsageSummary {
	u.mu.Lock()
	defer u.mu.Unlock()

	today := usageToday(u.now(), u.zone)
	todayKey := store.UsageDay(today, u.zone)
	price := u.pricing

	days := make([]UsageDayPoint, UsageChartDays)

	var totalSlotMs, totalJobs, totalBytes int64

	for i := range UsageChartDays {
		dt := today.AddDate(0, 0, -(UsageChartDays - 1 - i))
		key := store.UsageDay(dt, u.zone)
		du := u.byDay[key]
		days[i] = UsageDayPoint{
			Day:         key,
			Date:        dt,
			SlotMs:      du.SlotMs,
			Jobs:        du.Jobs,
			BytesBilled: du.BytesBilled,
			Cost:        price.Cost(du.SlotMs),
		}
		totalSlotMs += du.SlotMs
		totalJobs += du.Jobs
		totalBytes += du.BytesBilled
	}

	tod := u.byDay[todayKey]
	syncedAt := u.syncedAt
	if syncedAt.IsZero() {
		syncedAt = u.state.Watermark
	}

	return UsageSummary{
		Scope:              UsageScopeAll,
		Project:            u.project,
		Loading:            u.loading,
		SyncedAt:           syncedAt,
		Truncated:          u.state.Truncated,
		SyncError:          u.syncErr,
		Pricing:            price,
		TodayDay:           todayKey,
		TodaySlotMs:        tod.SlotMs,
		TodayJobs:          tod.Jobs,
		TodayBytesBilled:   tod.BytesBilled,
		TodayCost:          price.Cost(tod.SlotMs),
		Total30SlotMs:      totalSlotMs,
		Total30Jobs:        totalJobs,
		Total30BytesBilled: totalBytes,
		Total30Cost:        price.Cost(totalSlotMs),
		Days:               days,
	}
}

func (u *UserUsage) run(ctx context.Context) {
	defer close(u.done)

	ticker := time.NewTicker(u.interval)
	defer ticker.Stop()

	u.rekeyDays(ctx)
	u.syncOnce(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-u.wake:
			u.syncOnce(ctx)
		case <-ticker.C:
			u.syncOnce(ctx)
		}
	}
}

// rekeyDays moves cached jobs keyed by another zone's calendar (UTC in older
// builds, or the zone of an earlier launch) to u.zone's days, then reloads
// the cached totals so Today starts at local midnight before the first sync.
func (u *UserUsage) rekeyDays(ctx context.Context) {
	if u.db == nil {
		return
	}

	dbCtx, cancel := context.WithTimeout(ctx, usageDBTimeout)
	moved, err := u.db.RekeyUserUsageDays(dbCtx, u.zone)
	cancel()

	if err != nil {
		if ctx.Err() == nil {
			u.log.Warn("user usage: rekey days to the local zone", "err", err)
		}

		return
	}

	if moved == 0 {
		return
	}

	u.log.Info("user usage: moved jobs to local calendar days", "jobs", moved)

	u.mu.Lock()
	project, gen := u.project, u.gen
	u.mu.Unlock()

	if project != "" && u.loadCacheSync(project, gen) {
		u.notify()
	}
}

func (u *UserUsage) syncOnce(loopCtx context.Context) {
	// Wait for any locally recorded jobs to land in SQLite before reading cache.
	u.WaitLocal(usageDBTimeout)

	u.mu.Lock()
	project, gen := u.project, u.gen
	u.mu.Unlock()

	if project == "" || u.jobs == nil {
		return
	}

	// Load any cached days and sync state for this project before calling the API.
	if u.db != nil {
		if u.loadCacheSync(project, gen) {
			u.notify()
		}
	}

	u.mu.Lock()
	if gen != u.gen || project != u.project {
		u.mu.Unlock()

		return
	}

	passCtx, passCancel := context.WithTimeout(loopCtx, userUsageSyncTimeout)
	u.passCancel = passCancel
	u.loading = true
	state := u.state
	u.mu.Unlock()

	defer func() {
		passCancel()
		u.mu.Lock()
		if gen == u.gen {
			u.loading = false
			u.passCancel = nil
		}
		u.mu.Unlock()
	}()

	u.notify()

	syncStart := u.now().UTC()
	cold, minCreation, maxPages := planUserUsageSync(syncStart, u.zone, state)

	hitCap, ok := u.fetchSyncPages(passCtx, project, gen, syncStart, cold, minCreation, maxPages)
	if !ok || passCtx.Err() != nil {
		return
	}

	u.finishSync(passCtx, project, gen, syncStart, cold, hitCap)
}

func (u *UserUsage) fetchSyncPages(
	passCtx context.Context,
	project string,
	gen int,
	syncStart time.Time,
	cold bool,
	minCreation time.Time,
	maxPages int,
) (hitCap, ok bool) {
	var (
		token    string
		allOlder bool
	)

	for range maxPages {
		if passCtx.Err() != nil {
			return false, false
		}

		pageCtx, pageCancel := context.WithTimeout(passCtx, userUsagePageTimeout)
		page, err := u.jobs.ListJobs(pageCtx, bq.JobFilter{
			Project:     project,
			AllUsers:    false,
			MinCreation: minCreation,
			Limit:       userUsagePageSize,
			PageToken:   token,
			Fields:      bq.UsageJobFields,
		})
		pageCancel()

		if err != nil {
			u.recordSyncError(passCtx, project, gen, err)

			return false, false
		}

		batch, older := extractUserUsageJobs(page.Jobs, minCreation)
		allOlder = older

		if len(batch) > 0 {
			u.persistSyncPage(passCtx, project, gen, syncStart, cold, batch)
		}

		token = page.NextPageToken
		if token == "" || allOlder {
			break
		}
	}

	return token != "" && !allOlder, true
}

func (u *UserUsage) recordSyncError(passCtx context.Context, project string, gen int, err error) {
	if passCtx.Err() != nil {
		return
	}

	u.log.Warn("user usage: list jobs failed", "project", project, "err", err)
	u.mu.Lock()
	if gen == u.gen {
		u.syncErr = cutLineText(err.Error(), NoteErrorBytes)
		u.loading = false
	}
	u.mu.Unlock()
	u.notify()
}

func (u *UserUsage) persistSyncPage(passCtx context.Context, project string, gen int, syncStart time.Time, cold bool, batch []store.UserUsageJob) {
	if err := u.saveBatch(passCtx, project, gen, syncStart, batch, store.UserUsageSyncUpdate{}); err != nil {
		if passCtx.Err() == nil {
			u.log.Warn("user usage: save page", "project", project, "err", err)
		}

		return
	}

	if cold {
		// Update the UI progressively during a multi-page cold load.
		u.notify()
	}
}

func (u *UserUsage) finishSync(passCtx context.Context, project string, gen int, syncStart time.Time, cold, hitCap bool) {
	upd := store.UserUsageSyncUpdate{Watermark: &syncStart}

	if cold {
		upd.ColdLoadedAt = &syncStart
		upd.Truncated = &hitCap
	} else if hitCap {
		t := true
		upd.Truncated = &t
	}

	if err := u.saveBatch(passCtx, project, gen, syncStart, nil, upd); err != nil {
		if passCtx.Err() != nil {
			return
		}

		u.log.Warn("user usage: save sync state", "project", project, "err", err)
	}

	u.mu.Lock()
	if gen == u.gen {
		u.syncedAt = u.now().UTC()
		u.syncErr = ""
		u.loading = false
	}
	u.mu.Unlock()

	u.notify()
}

// planUserUsageSync chooses cold load vs incremental refresh and computes
// MinCreation and the page bound.
func planUserUsageSync(now time.Time, zone *time.Location, st store.UserUsageSyncState) (cold bool, minCreation time.Time, maxPages int) {
	now = now.UTC()
	windowStart := usageToday(now, zone).AddDate(0, 0, -(UsageChartDays - 1)).UTC()

	if st.ColdLoadedAt.IsZero() || st.Watermark.IsZero() || now.Sub(st.Watermark) > time.Duration(UsageChartDays)*24*time.Hour {
		return true, windowStart, maxUserUsageColdPages
	}

	minCreation = st.Watermark.Add(-UserUsageOverlap)
	if !st.OldestPending.IsZero() && st.OldestPending.Before(minCreation) {
		floor := now.Add(-UserUsagePendingLookback)
		if st.OldestPending.After(floor) {
			minCreation = st.OldestPending
		} else {
			minCreation = floor
		}
	}

	if minCreation.Before(windowStart) {
		minCreation = windowStart
	}

	return false, minCreation, maxUserUsageRefreshPages
}

func extractUserUsageJobs(listed []*bigquery.JobListJobs, minCreation time.Time) (jobs []store.UserUsageJob, allOlder bool) {
	if len(listed) == 0 {
		return nil, false
	}

	allOlder = true

	for _, j := range listed {
		uj, ok := userUsageJobFromList(j)
		if !ok {
			allOlder = false

			continue
		}

		if !uj.Created.Before(minCreation) {
			allOlder = false
			jobs = append(jobs, uj)
		}
	}

	return jobs, allOlder
}

func userUsageJobFromList(j *bigquery.JobListJobs) (store.UserUsageJob, bool) {
	if j == nil || j.Statistics == nil || j.Statistics.CreationTime <= 0 {
		return store.UserUsageJob{}, false
	}

	if j.Configuration != nil && j.Configuration.DryRun {
		return store.UserUsageJob{}, false
	}

	// Skip script child jobs: the parent script job carries the aggregate slot time.
	if j.Statistics.ParentJobId != "" {
		return store.UserUsageJob{}, false
	}

	jobID := ""
	if j.JobReference != nil && j.JobReference.JobId != "" {
		jobID = j.JobReference.JobId
	} else if j.Id != "" {
		jobID = j.Id
	}

	if jobID == "" {
		return store.UserUsageJob{}, false
	}

	var bytesBilled int64
	if j.Statistics.Query != nil {
		bytesBilled = max(j.Statistics.Query.TotalBytesBilled, 0)
	}

	return store.UserUsageJob{
		JobID:       jobID,
		Created:     time.UnixMilli(j.Statistics.CreationTime).UTC(),
		SlotMs:      max(j.Statistics.TotalSlotMs, 0),
		BytesBilled: bytesBilled,
		Done:        strings.EqualFold(j.State, "DONE") || j.ErrorResult != nil,
	}, true
}

func (u *UserUsage) loadCacheSync(project string, gen int) bool {
	if u.db == nil || project == "" {
		return false
	}

	from, to := usageWindow(u.now(), u.zone)

	ctx, cancel := context.WithTimeout(context.Background(), usageDBTimeout)
	defer cancel()

	rows, err := u.db.UserUsageRange(ctx, project, from, to)
	if err != nil {
		u.log.Warn("user usage: load cached daily totals", "project", project, "err", err)

		return false
	}

	st, err := u.db.UserUsageSyncState(ctx, project)
	if err != nil {
		u.log.Warn("user usage: load sync state", "project", project, "err", err)

		return false
	}

	u.mu.Lock()
	defer u.mu.Unlock()

	if gen != u.gen || project != u.project {
		return false
	}

	byDay := make(map[string]store.DailyUsage, len(rows))
	for _, r := range rows {
		byDay[r.Day] = r
	}

	u.byDay = byDay
	u.state = st

	return true
}

func (u *UserUsage) saveBatch(ctx context.Context, project string, gen int, now time.Time, jobs []store.UserUsageJob, upd store.UserUsageSyncUpdate) error {
	if u.db == nil {
		u.mu.Lock()
		u.saveMemLocked(project, now, jobs, upd)
		if gen == u.gen && project == u.project {
			u.loadMemCacheLocked(project)
		}
		u.mu.Unlock()

		return nil
	}

	dbCtx, cancel := context.WithTimeout(ctx, usageDBTimeout)
	err := u.db.SaveUserUsage(dbCtx, project, now, u.zone, jobs, upd)
	cancel()

	if err != nil {
		return err
	}

	u.WaitLocal(usageDBTimeout)
	u.loadCacheSync(project, gen)

	return nil
}

const maxMemUsageProjects = 32

func (u *UserUsage) saveMemLocked(project string, now time.Time, jobs []store.UserUsageJob, upd store.UserUsageSyncUpdate) {
	if project == "" {
		return
	}

	cutoff := store.UsageDay(now.In(u.zone).AddDate(0, 0, -store.UserUsageJobRetentionDays), u.zone)
	pm := u.ensureMemProjectLocked(project)

	for _, j := range jobs {
		if j.JobID == "" || j.Created.IsZero() || store.UsageDay(j.Created, u.zone) < cutoff {
			continue
		}

		pm[j.JobID] = j
	}

	for id, j := range pm {
		if store.UsageDay(j.Created, u.zone) < cutoff {
			delete(pm, id)
		}
	}

	u.updateMemSyncLocked(project, pm, upd)
}

func (u *UserUsage) ensureMemProjectLocked(project string) map[string]store.UserUsageJob {
	if pm := u.memJobs[project]; pm != nil {
		return pm
	}

	if len(u.memJobs) >= maxMemUsageProjects {
		for k := range u.memJobs {
			if k != project && k != u.project {
				delete(u.memJobs, k)
				delete(u.memSync, k)

				break
			}
		}
	}

	pm := make(map[string]store.UserUsageJob)
	u.memJobs[project] = pm

	return pm
}

func (u *UserUsage) updateMemSyncLocked(project string, pm map[string]store.UserUsageJob, upd store.UserUsageSyncUpdate) {
	st := u.memSync[project]
	st.Project = project

	if upd.Watermark != nil {
		st.Watermark = upd.Watermark.UTC()
	}

	if upd.ColdLoadedAt != nil {
		st.ColdLoadedAt = upd.ColdLoadedAt.UTC()
	}

	if upd.Truncated != nil {
		st.Truncated = *upd.Truncated
	}

	var oldest time.Time
	for _, j := range pm {
		if !j.Done && (oldest.IsZero() || j.Created.Before(oldest)) {
			oldest = j.Created
		}
	}

	st.OldestPending = oldest
	u.memSync[project] = st
}

func (u *UserUsage) loadMemCacheLocked(project string) {
	byDay := make(map[string]store.DailyUsage)
	for _, j := range u.memJobs[project] {
		day := store.UsageDay(j.Created, u.zone)
		cur := byDay[day]
		cur.Day = day
		cur.SlotMs += j.SlotMs
		cur.Jobs++
		cur.BytesBilled += j.BytesBilled
		byDay[day] = cur
	}

	u.byDay = byDay
	st := u.memSync[project]
	st.Project = project
	u.state = st
}

func (u *UserUsage) notify() {
	if u.onChange != nil {
		u.onChange()
	}
}
