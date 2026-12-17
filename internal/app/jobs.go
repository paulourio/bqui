package app

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// JobsBackend lists, inspects and cancels jobs.
type JobsBackend interface {
	ListJobs(ctx context.Context, f bq.JobFilter) (*bq.JobPage, error)
	GetJob(ctx context.Context, ref bq.JobRef) (*bigquery.Job, error)
	CancelJob(ctx context.Context, ref bq.JobRef) error
}

var _ JobsBackend = (*bq.Client)(nil)

// JobRow is one line of the job history.
type JobRow struct {
	Ref   bq.JobRef
	State string // pending, running, done, error
	Type  string // QUERY, LOAD, EXTRACT, COPY
	User  string
	// Account is the account that ran a local run, beside User's "this
	// Mac" ("" for listed jobs, whose User is the account): u: reads both.
	Account     string
	Created     time.Time
	Ended       time.Time // zero while the job runs, or when unknown
	Duration    time.Duration
	Processed   int64
	SlotMs      int64
	ParentJobID string
	Statement   string
	CacheHit    bool
	SQL         string
	Error       string
	Labels      map[string]string // the job's labels, shared with the listing
}

// Summary returns the query collapsed to one line; a server sort's job
// reads "Re-sort of <job> by <column> ▼" (ResortLabel) and a derived-column
// job reads "Add <alias> to <job>" (DeriveLabel).
func (r JobRow) Summary() string {
	if label, ok := ResortLabel(r.SQL); ok {
		return label
	}

	if label, ok := DeriveLabel(r.SQL); ok {
		return label
	}

	return strings.Join(strings.Fields(r.SQL), " ")
}

// SummaryPrefix returns the first n bytes of Summary(sql), cut at a rune
// boundary, reading at most 16n bytes of sql: its cost does not grow with
// the query (a summary of SQL that is mostly whitespace may come out
// shorter).
func SummaryPrefix(sql string, n int) string {
	if n <= 0 {
		return ""
	}

	if label, ok := ResortLabel(sql); ok {
		return label[:runeCut(label, n)]
	}

	if label, ok := DeriveLabel(sql); ok {
		return label[:runeCut(label, n)]
	}

	if scan := 16 * n; len(sql) > scan {
		sql = sql[:runeCut(sql, scan)]
	}

	s := strings.Join(strings.Fields(sql), " ")

	return s[:runeCut(s, n)]
}

// runeCut returns the largest index <= n (and <= len(s)) at a rune
// boundary of s.
func runeCut(s string, n int) int {
	if n >= len(s) {
		return len(s)
	}

	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}

	return n
}

// JobRowFromList converts a jobs.list entry.
func JobRowFromList(j *bigquery.JobListJobs) JobRow {
	if j == nil {
		return JobRow{}
	}

	r := JobRow{User: j.UserEmail, State: strings.ToLower(j.State)}

	if ref := j.JobReference; ref != nil {
		r.Ref = bq.JobRef{Project: ref.ProjectId, JobID: ref.JobId, Location: ref.Location}
	}

	if j.ErrorResult != nil {
		r.State, r.Error = "error", j.ErrorResult.Message
	}

	fillJobRow(&r, j.Configuration, j.Statistics)

	return r
}

// JobRowFromJob converts a full job.
func JobRowFromJob(j *bigquery.Job) JobRow {
	if j == nil {
		return JobRow{}
	}

	r := JobRow{User: j.UserEmail}

	if ref := j.JobReference; ref != nil {
		r.Ref = bq.JobRef{Project: ref.ProjectId, JobID: ref.JobId, Location: ref.Location}
	}

	if st := j.Status; st != nil {
		r.State = strings.ToLower(st.State)
		if st.ErrorResult != nil {
			r.State, r.Error = "error", st.ErrorResult.Message
		}
	}

	fillJobRow(&r, j.Configuration, j.Statistics)

	return r
}

func fillJobRow(r *JobRow, cfg *bigquery.JobConfiguration, st *bigquery.JobStatistics) {
	if cfg != nil {
		r.Type, r.Labels = cfg.JobType, cfg.Labels
		if cfg.Query != nil {
			r.SQL = cfg.Query.Query
		}
	}

	if st == nil {
		return
	}

	if st.CreationTime > 0 { // 0 is unknown, not 1970
		r.Created = time.UnixMilli(st.CreationTime)
	}

	r.SlotMs = st.TotalSlotMs
	r.ParentJobID = st.ParentJobId

	if st.EndTime > 0 {
		r.Ended = time.UnixMilli(st.EndTime)
	}

	if st.EndTime > 0 && st.StartTime > 0 {
		r.Duration = time.Duration(st.EndTime-st.StartTime) * time.Millisecond
	}

	if q := st.Query; q != nil {
		r.Processed, r.Statement, r.CacheHit = q.TotalBytesProcessed, q.StatementType, q.CacheHit
	}
}

// Destination returns the job's result table, if any.
func Destination(j *bigquery.Job) *bq.TableRef {
	if j == nil || j.Configuration == nil || j.Configuration.Query == nil || j.Configuration.Query.DestinationTable == nil {
		return nil
	}

	d := j.Configuration.Query.DestinationTable

	return &bq.TableRef{Project: d.ProjectId, Dataset: d.DatasetId, Table: d.TableId}
}

// JobSections renders the console's "Job information" for a job.
func (f Formatter) JobSections(j *bigquery.Job) []Section {
	if j == nil {
		return nil
	}

	row := JobRowFromJob(j)

	query := Section{Title: "Query"}
	query.sql("SQL", row.SQL, row.Ref.JobID, false)

	return nonEmpty(f.jobInfo(j, row), jobErrors(j), f.jobStats(j), jobTables(j), query)
}

func (f Formatter) jobInfo(j *bigquery.Job, row JobRow) Section {
	info := Section{Title: "Job information"}
	info.mono("Job ID", row.Ref.Project+":"+row.Ref.Location+"."+row.Ref.JobID)
	info.add("User", row.User)
	info.add("Location", row.Ref.Location)
	info.add("State", strings.ToUpper(row.State))
	info.add("Job type", row.Type)
	info.add("Statement", row.Statement)

	if st := j.Statistics; st != nil && st.Query != nil {
		info.add("DDL operation", DDLOperationText(st.Query.DdlOperationPerformed))
	}

	if st := j.Statistics; st != nil {
		info.add("Created", f.Millis(st.CreationTime))
		info.add("Started", f.Millis(st.StartTime))
		info.add("Ended", f.Millis(st.EndTime))

		if row.Duration > 0 {
			info.add("Duration", row.Duration.Round(time.Millisecond).String())
		}

		info.mono("Parent job", st.ParentJobId)

		if st.NumChildJobs > 0 {
			info.add("Child jobs", Count(uint64(st.NumChildJobs)))
		}

		if st.SessionInfo != nil {
			info.mono("Session", st.SessionInfo.SessionId)
		}

		info.mono("Reservation", st.ReservationId)
	}

	if cfg := j.Configuration; cfg != nil && cfg.Query != nil {
		info.add("Priority", cfg.Query.Priority)
		info.add("Labels", labels(cfg.Labels))

		if cfg.Query.MaximumBytesBilled > 0 {
			info.add("Maximum bytes billed", Bytes(cfg.Query.MaximumBytesBilled))
		}
	}

	return info
}

func (f Formatter) jobStats(j *bigquery.Job) Section {
	stats := Section{Title: "Statistics"}

	st := j.Statistics
	if st == nil {
		return stats
	}

	if q := st.Query; q != nil {
		stats.add("Bytes processed", bytesOrZero(q.TotalBytesProcessed))
		stats.add("Bytes billed", bytesOrZero(q.TotalBytesBilled))
		stats.add("Cache hit", yesNo(q.CacheHit))

		for _, c := range []struct {
			k string
			v int64
		}{
			{"Rows affected", q.NumDmlAffectedRows},
			{"Partitions processed", q.TotalPartitionsProcessed},
			{"Stages", int64(len(q.QueryPlan))},
		} {
			if c.v > 0 {
				stats.add(c.k, Count(uint64(c.v)))
			}
		}

		if q.DmlStats != nil {
			for _, c := range DMLCounts(q.StatementType, q.DmlStats, 0) {
				stats.add("Rows "+c.Verb, CountInt(c.Rows))
			}
		}
	}

	if st.TotalSlotMs > 0 {
		stats.add("Slot time", (time.Duration(st.TotalSlotMs) * time.Millisecond).String())
		if f.Pricing.Shown() {
			stats.add("Slot-time cost", f.Pricing.Format(f.Pricing.Cost(st.TotalSlotMs)))
		}
	}

	return stats
}

func jobTables(j *bigquery.Job) Section {
	tables := Section{Title: "Tables"}

	if d := Destination(j); d != nil {
		tables.table("Destination", "", *d)
	}

	if st := j.Statistics; st != nil && st.Query != nil {
		q := st.Query
		if t := q.DdlTargetTable; t != nil {
			tables.table("DDL target", DDLTargetText(q), tableRefOf(t))
		} else {
			tables.mono("DDL target", DDLTargetText(q))
		}

		if t := q.DdlDestinationTable; t != nil {
			tables.table("Renamed to", "", tableRefOf(t))
		}

		for _, t := range q.ReferencedTables {
			tables.table("Referenced", "", tableRefOf(t))
		}
	}

	return tables
}

func tableRefOf(t *bigquery.TableReference) bq.TableRef {
	return bq.TableRef{Project: t.ProjectId, Dataset: t.DatasetId, Table: t.TableId}
}

func jobErrors(j *bigquery.Job) Section {
	errs := Section{Title: "Errors"}

	st := j.Status
	if st == nil {
		return errs
	}

	if st.ErrorResult != nil {
		errs.add("Error", errorText(st.ErrorResult))
	}

	for _, e := range st.Errors {
		if st.ErrorResult == nil || e.Message != st.ErrorResult.Message {
			errs.add("Detail", errorText(e))
		}
	}

	return errs
}

func bytesOrZero(n int64) string {
	if n == 0 {
		return "0 B"
	}

	return Bytes(n)
}

func errorText(e *bigquery.ErrorProto) string {
	s := e.Message
	if e.Reason != "" {
		s += " (" + e.Reason + ")"
	}

	if e.Location != "" {
		s += " at " + e.Location
	}

	return s
}

// History is the job-history view model: one project's jobs, newest first,
// loaded page by page. Methods run on the UI thread; fetches go through post.
type History struct {
	be      JobsBackend
	post    func(func())
	changed func()

	project  string
	allUsers bool
	rows     []JobRow
	next     string
	loading  bool
	err      error
	gen      int

	// query is the active search (SetQuery); window, states and impossible
	// are the server-side filters sent to jobs.list, resolved at at (the
	// last Reload).
	query      JobQuery
	window     JobWindow
	states     []string
	impossible bool
	at         time.Time
	cut        bool
	cutToken   string // NextPageToken held when unfiltered paging stopped at MaxHistoryRows
	// scanned counts raw jobs.list entries inspected since Reload; oldest is
	// the oldest creation time seen across them; scanLimit bounds automatic
	// paging (MaxHistoryRows unfiltered, MaxSearchScanRows while searching,
	// extended by SearchMore up to MaxSearchScanTotal); filteredOnly records
	// that non-matching rows were pruned past MaxHistoryRows so a later
	// filter change reloads from the start.
	scanned      int
	emptyPages   int
	oldest       time.Time
	scanLimit    int
	filteredOnly bool
	now          func() time.Time
}

const maxEmptyHistoryPages = 10

// HistoryPage is how many jobs one unfiltered fetch returns; HistorySearchPage
// is the larger page used while scanning for a search filter. MaxHistoryRows
// caps how many jobs stay in memory across an 8-hour session; MaxSearchScanRows
// bounds automatic scanning per search, and MaxSearchScanTotal caps repeated
// SearchMore presses.
const (
	HistoryPage        = 50
	HistorySearchPage  = 250
	MaxHistoryRows     = 1000
	MaxSearchScanRows  = 5000
	MaxSearchScanTotal = 25000
)

// NewHistory creates an empty history.
func NewHistory(be JobsBackend, post func(func()), changed func()) *History {
	return &History{be: be, post: post, changed: changed, scanLimit: MaxHistoryRows, now: time.Now}
}

func (h *History) initialScanLimit() int {
	if h.query.HasClientFilter() {
		return MaxSearchScanRows
	}

	return MaxHistoryRows
}

// Reload starts over for a project (allUsers: project-wide history). The
// fetch starts before the change is reported, so listeners see the list
// loading rather than empty.
func (h *History) Reload(project string, allUsers bool) {
	h.gen++
	h.project, h.allUsers = project, allUsers
	h.rows, h.next, h.err, h.loading, h.cut, h.cutToken = nil, "", nil, false, false, ""
	h.scanned, h.emptyPages, h.oldest, h.filteredOnly = 0, 0, time.Time{}, false
	h.scanLimit = h.initialScanLimit()
	h.at = h.now()
	h.fetch()
	h.changed()
}

// Reset drops loaded jobs and cancels any in-flight fetch (used when the
// billing project changes while a jobs scope is not shown).
func (h *History) Reset() {
	h.gen++
	h.project = ""
	h.rows, h.next, h.err, h.loading, h.cut, h.cutToken = nil, "", nil, false, false, ""
	h.scanned, h.emptyPages, h.oldest, h.filteredOnly = 0, 0, time.Time{}, false
	h.scanLimit = h.initialScanLimit()
	h.changed()
}

// SetWindow sets the creation-time window later fetches send to jobs.list
// (a search's past: and between:) and, when it changed, refetches a
// history that has loaded before. It reports whether it refetched.
func (h *History) SetWindow(w JobWindow) bool {
	if w == h.window {
		return false
	}

	h.window = w
	if h.project == "" {
		return false
	}

	h.Reload(h.project, h.allUsers)

	return true
}

// SetQuery records the active job search query, forwarding its creation-time
// window and stateFilter to jobs.list and refetching when server-side filters
// changed or when a previous deep search pruned non-matching rows. It reports
// whether it refetched.
func (h *History) SetQuery(q JobQuery) bool {
	w := q.Window()
	states, impossible := q.StateFilter()
	queryChanged := !slices.Equal(h.query.q.Terms(), q.q.Terms())

	// If every job for the current server filter is already in memory, a
	// narrower state: filter (e.g. state:done after loading all states) can be
	// answered immediately without wiping the table or round-tripping.
	complete := h.project != "" && h.next == "" && !h.cut && !h.filteredOnly && !h.loading && h.err == nil
	if complete && w == h.window && !impossible && statesSubset(states, h.states) {
		states = h.states
	}

	serverChanged := w != h.window || !slices.Equal(states, h.states) || impossible != h.impossible
	needReload := h.filteredOnly && queryChanged

	h.query = q
	h.window = w
	h.states = states
	h.impossible = impossible

	if q.HasClientFilter() {
		if h.scanLimit < MaxSearchScanRows {
			h.scanLimit = MaxSearchScanRows
		}

		// Resume past an unfiltered MaxHistoryRows cap without re-fetching
		// the first MaxHistoryRows pages.
		if h.cut && h.next == "" && h.cutToken != "" {
			h.next, h.cutToken, h.cut = h.cutToken, "", false
		}
	} else {
		h.scanLimit = MaxHistoryRows
		if !h.filteredOnly && len(h.rows) >= MaxHistoryRows && h.next != "" {
			h.cutToken, h.next, h.cut = h.next, "", true
		}
	}

	if (serverChanged || needReload) && h.project != "" {
		h.Reload(h.project, h.allUsers)

		return true
	}

	return false
}

// statesSubset reports whether every BigQuery state in sub is covered by sup
// (nil means all states: pending, running, done).
func statesSubset(sub, sup []string) bool {
	if len(sup) == 0 {
		return true
	}

	if len(sub) == 0 {
		return false
	}

	for _, s := range sub {
		if !slices.Contains(sup, s) {
			return false
		}
	}

	return true
}

// Window returns the creation-time window fetches send to jobs.list.
func (h *History) Window() JobWindow { return h.window }

// Filter keeps the loaded rows matching q. Time windows resolve at the
// instant the list was fetched, so loaded rows get the very bounds the
// jobs.list call got.
func (h *History) Filter(q JobQuery) []JobRow {
	at := h.at
	if at.IsZero() {
		at = h.now()
	}

	return q.Filter(h.rows, at)
}

// CutNote describes a time window or search scan that stopped before BigQuery
// ran out of jobs: short for the header, tip for its tooltip. Both are ""
// unless the cap stopped loading.
func (h *History) CutNote() (short, tip string) {
	if !h.cut {
		return "", ""
	}

	if h.filteredOnly {
		tip = "Searched the newest " + CountInt(int64(h.scanned)) + " jobs"
		if !h.oldest.IsZero() {
			bound := h.oldest.Local().Format("2006-01-02 15:04")
			if h.CanScanOlder() {
				return "searched " + CountInt(int64(h.scanned)) + " to " + bound,
					tip + " (to " + bound + "). Press Enter in the search box to search older jobs."
			}

			return "cut at " + bound, tip + ": jobs created before " + bound + " are left out."
		}

		return "searched " + CountInt(int64(h.scanned)), tip + "."
	}

	if h.window.IsZero() || len(h.rows) == 0 {
		return "", ""
	}

	tip = "The time window holds more than " + CountInt(MaxHistoryRows) +
		" jobs. Only the newest " + CountInt(MaxHistoryRows) + " are loaded"

	for _, r := range slices.Backward(h.rows) {
		if c := r.Created; !c.IsZero() {
			bound := c.Local().Format("2006-01-02 15:04")

			return "cut at " + bound, tip + ": jobs created before " + bound + " are left out."
		}
	}

	return "cut", tip + "."
}

// CanLoadMore reports whether LoadMore would fetch: a next page exists,
// no fetch is in flight, the last one did not fail and the current scan
// budget has not been reached. After a failure only Reload or SearchMore
// tries again, so paging never retries a failing page in a loop.
func (h *History) CanLoadMore() bool {
	return h.next != "" && !h.loading && h.err == nil && h.scanned < h.scanLimit && len(h.rows) < MaxHistoryRows
}

// CanScanOlder reports whether a filtered search paused at its per-burst scan
// limit while BigQuery still has older pages (Enter / SearchMore continues).
func (h *History) CanScanOlder() bool {
	return h.next != "" && !h.loading && h.err == nil &&
		h.query.HasClientFilter() && h.scanned >= h.scanLimit &&
		h.scanned < MaxSearchScanTotal && len(h.rows) < MaxHistoryRows
}

// LoadMore fetches the next page when CanLoadMore.
func (h *History) LoadMore() {
	if h.CanLoadMore() {
		h.fetch()
	}
}

// SearchMore fetches jobs on an explicit user submit (Enter in the search
// box): retries a failed page, loads the next page (extending the scan budget
// up to MaxSearchScanTotal when paused at the limit), or reloads fresh jobs
// when every page has been read. It reports whether a fetch started.
func (h *History) SearchMore() bool {
	if h.loading || h.project == "" || h.window.Empty() || h.impossible {
		return false
	}

	if h.err != nil {
		if h.next != "" && len(h.rows) < MaxHistoryRows && h.scanned < MaxSearchScanTotal {
			h.err = nil
			if h.scanned >= h.scanLimit {
				h.scanLimit = min(h.scanLimit+MaxSearchScanRows, MaxSearchScanTotal)
			}

			h.cut = false
			h.fetch()
			h.changed()

			return true
		}

		h.Reload(h.project, h.allUsers)

		return true
	}

	if h.next != "" && len(h.rows) < MaxHistoryRows && h.scanned < MaxSearchScanTotal {
		if h.scanned >= h.scanLimit {
			h.scanLimit = min(h.scanLimit+MaxSearchScanRows, MaxSearchScanTotal)
		}

		h.cut = false
		h.fetch()
		h.changed()

		return true
	}

	h.Reload(h.project, h.allUsers)

	return true
}

// Rows returns the loaded jobs.
func (h *History) Rows() []JobRow { return h.rows }

// Scanned returns how many raw jobs.list entries have been inspected since the
// last Reload.
func (h *History) Scanned() int { return h.scanned }

// Loading reports whether a fetch is in flight; HasMore whether more exist.
func (h *History) Loading() bool { return h.loading }

// HasMore reports whether another page exists.
func (h *History) HasMore() bool { return h.next != "" }

// Err returns the last fetch error.
func (h *History) Err() error { return h.err }

// AllUsers reports whether project-wide history is shown.
func (h *History) AllUsers() bool { return h.allUsers }

// Bounds of a fetch error in the jobs list's note: the note shows its first
// line cut to NoteErrorBytes, its tooltip up to NoteTipBytes (a server or
// proxy can answer with a whole HTML page).
const (
	NoteErrorBytes = 200
	NoteTipBytes   = 4096
)

// EmptyNote is the note over the jobs list when it shows shown rows
// (filtered: a search is on), or "" when rows show. It tells a missing
// billing project, a failed or running fetch, a search that matched
// nothing and an empty history apart. A search covers only the loaded
// jobs, which the note says while more exist.
func (h *History) EmptyNote(shown int, filtered bool) string {
	switch {
	case shown > 0:
		return ""
	case h.project == "":
		return "Choose a billing project in the status bar to list jobs."
	case h.err != nil:
		return "Could not list jobs: " + cutLineText(h.err.Error(), NoteErrorBytes)
	case h.loading && filtered && (len(h.rows) > 0 || h.scanned > 0):
		return "Searching older jobs…"
	case h.loading:
		return "Loading jobs…"
	case filtered && h.CanScanOlder():
		return "No match in the newest " + CountInt(int64(h.scanned)) + " jobs. Press Enter to search older."
	case filtered && !h.allUsers && h.query.HasUserFilter() && h.next == "":
		return "No match in My jobs — switch to Project jobs to search other users."
	case filtered && h.filteredOnly && h.scanned >= MaxSearchScanTotal:
		return "No match in the newest " + CountInt(int64(h.scanned)) + " jobs."
	case filtered && len(h.rows) >= MaxHistoryRows:
		return "No match in the newest " + CountInt(MaxHistoryRows) + " jobs."
	case filtered && h.next != "":
		return "No loaded jobs match."
	case filtered && (len(h.rows) > 0 || h.scanned > 0 || h.window.Empty() || h.impossible || !h.window.IsZero() || len(h.states) > 0):
		return "No jobs match."
	case h.allUsers:
		return "No jobs in " + h.project + "."
	}

	return "You have no jobs in " + h.project + "."
}

// EmptyNoteTip is the tooltip of EmptyNote's error: the whole error, up to
// NoteTipBytes; "" without an error.
func (h *History) EmptyNoteTip() string {
	if h.err == nil {
		return ""
	}

	return cutText(h.err.Error(), NoteTipBytes)
}

// cutLineText returns s's first line cut to at most n bytes at a rune
// boundary, ending in "…" when anything was left out.
func cutLineText(s string, n int) string {
	i := strings.IndexAny(s, "\r\n")
	if i < 0 {
		return cutText(s, n)
	}

	line := s[:i]

	return line[:runeCut(line, n)] + "…"
}

// cutText cuts s to at most n bytes at a rune boundary, ending in "…" when
// cut.
func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return s[:runeCut(s, n)] + "…"
}

func (h *History) fetch() {
	if h.project == "" {
		return
	}

	// No job fits an empty window (past:1d between:30d-15d) or an impossible
	// state combination (state:running state:error).
	if h.window.Empty() || h.impossible {
		return
	}

	h.loading = true
	gen, token := h.gen, h.next

	limit := HistoryPage
	if h.query.HasClientFilter() {
		limit = HistorySearchPage
	}

	filter := bq.JobFilter{
		Project:   h.project,
		AllUsers:  h.allUsers,
		States:    slices.Clone(h.states),
		Limit:     limit,
		PageToken: token,
		Fields:    bq.HistoryJobFields,
	}
	filter.MinCreation, filter.MaxCreation = h.window.Bounds(h.at)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		defer cancel()

		page, err := h.be.ListJobs(ctx, filter)

		h.post(func() {
			if gen != h.gen {
				return
			}

			h.loading, h.err = false, err

			if err == nil {
				h.appendPage(page)
			}

			h.changed()
		})
	}()
}

func (h *History) appendPage(page *bq.JobPage) {
	if page == nil {
		h.next = ""

		return
	}

	if len(page.Jobs) == 0 {
		h.emptyPages++
		if h.emptyPages >= maxEmptyHistoryPages {
			h.next = ""

			return
		}
	} else {
		h.emptyPages = 0
	}

	searching := h.query.HasClientFilter()
	at := h.at
	if at.IsZero() {
		at = h.now()
	}

	// When a filtered search crosses MaxHistoryRows raw jobs, prune
	// non-matching rows in place so memory stays bounded at MaxHistoryRows
	// matches while scanning deeper into BigQuery history.
	if searching && !h.filteredOnly && len(h.rows)+len(page.Jobs) > MaxHistoryRows {
		h.rows = h.query.Filter(h.rows, at)
		h.filteredOnly = true
	}

	if h.filteredOnly {
		h.appendFilteredPage(page, at)

		return
	}

	h.appendRawPage(page, searching)
}

func (h *History) appendFilteredPage(page *bq.JobPage, at time.Time) {
	for i, j := range page.Jobs {
		row := JobRowFromList(j)
		if !row.Created.IsZero() {
			h.oldest = row.Created
		}

		if h.scanned >= MaxSearchScanTotal || len(h.rows) >= MaxHistoryRows {
			h.cut = true

			break
		}

		h.scanned++
		if h.query.Match(&row, at) {
			h.rows = append(h.rows, row)
		}

		if i == len(page.Jobs)-1 && (len(h.rows) >= MaxHistoryRows || h.scanned >= h.scanLimit) && page.NextPageToken != "" {
			h.cut = true
		}
	}

	if len(h.rows) >= MaxHistoryRows || h.scanned >= MaxSearchScanTotal {
		h.next = ""

		return
	}

	h.next = page.NextPageToken
	if h.scanned >= h.scanLimit && h.next != "" {
		h.cut = true
	}
}

func (h *History) appendRawPage(page *bq.JobPage, searching bool) {
	for i, j := range page.Jobs {
		row := JobRowFromList(j)
		if !row.Created.IsZero() {
			h.oldest = row.Created
		}

		if len(h.rows) >= MaxHistoryRows {
			h.cut = true

			break
		}

		h.rows = append(h.rows, row)
		h.scanned++

		if i == len(page.Jobs)-1 && len(h.rows) >= MaxHistoryRows && page.NextPageToken != "" {
			h.cut = true
		}
	}

	if len(h.rows) >= MaxHistoryRows {
		h.next = ""
		if !searching && page.NextPageToken != "" {
			h.cutToken = page.NextPageToken
		}

		return
	}

	h.next = page.NextPageToken
}

// LocalUser labels runs from the local history (they may predate jobs.list
// retention, or have no job at all).
const LocalUser = "this Mac"

// LocalRun is one local run as the job lists read it: History's Runs
// scope (store.Run) and Telescope (store.PickerRun) give the same fields.
type LocalRun struct {
	Project, Location, JobID string
	State                    string // as recorded: running, fetching, done, failed, cancelled
	User                     string // the account, "" when unknown
	SQL, Error               string
	Started                  time.Time
	Elapsed                  time.Duration
	Bytes                    int64
	SlotMs                   int64
}

// LocalJobRow is the one way a local run becomes a job row, so History and
// Telescope read the same user and state: User is LocalUser with the
// account in Account, and the state is a job's (docs/search-grammar.md
// 2.1): failed and cancelled runs ended with an error, as BigQuery reports
// such jobs, and a run fetching its rows is still running.
func LocalJobRow(r LocalRun) JobRow {
	row := JobRow{
		Ref:   bq.JobRef{Project: r.Project, JobID: r.JobID, Location: r.Location},
		State: localJobState(r.State), Type: "QUERY", User: LocalUser, Account: r.User,
		Created: r.Started, Duration: r.Elapsed, Processed: r.Bytes, SlotMs: r.SlotMs, SQL: r.SQL, Error: r.Error,
	}
	if r.Elapsed > 0 {
		row.Ended = r.Started.Add(r.Elapsed)
	}

	return row
}

func localJobState(state string) string {
	switch state {
	case "failed", "cancelled":
		return "error"
	case "fetching":
		return "running"
	}

	return state
}

// JobRowsFromRuns converts local run history to job rows (LocalJobRow).
func JobRowsFromRuns(runs []store.Run) []JobRow {
	out := make([]JobRow, 0, len(runs))

	for _, r := range runs {
		out = append(out, LocalJobRow(LocalRun{
			Project: r.Project, Location: r.Location, JobID: r.JobID, State: r.State, User: r.User,
			SQL: r.SQL, Error: r.Error, Started: r.Started, Elapsed: r.Elapsed, Bytes: r.Bytes, SlotMs: r.SlotMs,
		}))
	}

	return out
}

// Project is the project used by the current History scope.
func (h *History) Project() string { return h.project }
