package app

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/search"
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
	Ref       bq.JobRef
	State     string // pending, running, done, error
	Type      string // QUERY, LOAD, EXTRACT, COPY
	User      string
	Created   time.Time
	Duration  time.Duration
	Processed int64
	SlotMs    int64
	Statement string
	CacheHit  bool
	SQL       string
	Error     string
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
		r.Type = cfg.JobType
		if cfg.Query != nil {
			r.SQL = cfg.Query.Query
		}
	}

	if st == nil {
		return
	}

	r.Created = time.UnixMilli(st.CreationTime)
	r.SlotMs = st.TotalSlotMs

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
}

// HistoryPage is how many jobs one fetch returns; MaxHistoryRows caps how
// many jobs stay in memory across an 8-hour session.
const (
	HistoryPage    = 50
	MaxHistoryRows = 1000
)

// NewHistory creates an empty history.
func NewHistory(be JobsBackend, post func(func()), changed func()) *History {
	return &History{be: be, post: post, changed: changed}
}

// Reload starts over for a project (allUsers: project-wide history). The
// fetch starts before the change is reported, so listeners see the list
// loading rather than empty.
func (h *History) Reload(project string, allUsers bool) {
	h.gen++
	h.project, h.allUsers = project, allUsers
	h.rows, h.next, h.err, h.loading = nil, "", nil, false
	h.fetch()
	h.changed()
}

// CanLoadMore reports whether LoadMore would fetch: a next page exists,
// no fetch is in flight and the last one did not fail. After a failure
// only Reload (the Refresh button) tries again, so paging never retries
// a failing page in a loop.
func (h *History) CanLoadMore() bool { return h.next != "" && !h.loading && h.err == nil }

// LoadMore fetches the next page when CanLoadMore.
func (h *History) LoadMore() {
	if h.CanLoadMore() {
		h.fetch()
	}
}

// Rows returns the loaded jobs.
func (h *History) Rows() []JobRow { return h.rows }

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
	case h.loading && filtered && len(h.rows) > 0:
		return "Searching older jobs…"
	case h.loading:
		return "Loading jobs…"
	case filtered && len(h.rows) >= MaxHistoryRows:
		return "No match in the newest " + CountInt(MaxHistoryRows) + " jobs."
	case filtered && h.next != "":
		return "No loaded jobs match."
	case filtered && len(h.rows) > 0:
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

	h.loading = true
	gen, project, all, token := h.gen, h.project, h.allUsers, h.next

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		defer cancel()

		page, err := h.be.ListJobs(ctx, bq.JobFilter{Project: project, AllUsers: all, Limit: HistoryPage, PageToken: token})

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
	for _, j := range page.Jobs {
		if len(h.rows) >= MaxHistoryRows {
			break
		}

		h.rows = append(h.rows, JobRowFromList(j))
	}

	if len(h.rows) >= MaxHistoryRows {
		h.next = ""

		return
	}

	h.next = page.NextPageToken
}

// LocalUser labels runs from the local history (they may predate jobs.list
// retention, or have no job at all).
const LocalUser = "this Mac"

// JobRowsFromRuns converts local run history to job rows.
func JobRowsFromRuns(runs []store.Run) []JobRow {
	out := make([]JobRow, 0, len(runs))

	for _, r := range runs {
		state := r.State
		if state == "failed" || state == "cancelled" {
			state = "error"
		}

		out = append(out, JobRow{
			Ref:   bq.JobRef{Project: r.Project, JobID: r.JobID, Location: r.Location},
			State: state, Type: "QUERY", User: LocalUser, Created: r.Started, Duration: r.Elapsed,
			Processed: r.Bytes, SQL: r.SQL, Error: r.Error,
		})
	}

	return out
}

// jobGrammar is the job lists' grammar: job: matches the job ID, and each
// other field has a qualifier of its own. A bare term searches all of them.
var jobGrammar = search.Schema{
	Fields:  []string{"job", "user", "state", "type", "error", "sql"},
	Default: []string{"job", "user", "state", "type", "error", "sql"},
}

// Field implements search.Row for the job lists.
func (r JobRow) Field(name string) (string, bool) {
	switch name {
	case "job":
		return r.Ref.JobID, true
	case "user":
		return r.User, true
	case "state":
		return r.State, true
	case "type":
		return r.Type, true
	case "error":
		return r.Error, true
	case "sql":
		return r.SQL, true
	}

	return "", false
}

// FilterJobRows keeps the rows that match q under the job grammar (see
// jobGrammar): every term must match, so "word shakes" keeps the rows whose
// SQL, job ID or user contain both words.
func FilterJobRows(rows []JobRow, q string) []JobRow {
	query := search.Parse(q, jobGrammar)
	if query.Empty() {
		return rows
	}

	var out []JobRow

	for i := range rows {
		if query.Match(&rows[i]) {
			out = append(out, rows[i])
		}
	}

	return out
}

// Project is the project used by the current History scope.
func (h *History) Project() string { return h.project }
