package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

var searchNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func searchRows() []JobRow {
	return []JobRow{
		{
			Ref: bq.JobRef{Project: "proj-sales", JobID: "bquxjob_aa11"}, State: "done", Type: "QUERY",
			User: "ann@example.com", SQL: "SELECT word FROM shakespeare", Created: searchNow.Add(-2 * time.Hour),
			Labels: map[string]string{"team": "Data-Eng", "env": "prod"},
		},
		{
			Ref: bq.JobRef{Project: "proj-ops", JobID: "bquxjob_bb22"}, State: "error", Type: "LOAD",
			User: "bob@example.com", SQL: "", Error: "Quota exceeded", Created: searchNow.Add(-20 * 24 * time.Hour),
			Labels: map[string]string{"env": "staging"},
		},
		{
			Ref: bq.JobRef{Project: "proj-sales", JobID: "bquxjob_cc33"}, State: "running", Type: "QUERY",
			User: "cara@example.com", SQL: "SELECT São FROM t GROUP BY 1", Created: searchNow.Add(-40 * 24 * time.Hour),
		},
	}
}

func jobIDs(rows []JobRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, strings.TrimPrefix(r.Ref.JobID, "bquxjob_"))
	}

	return out
}

// TestJobQueryPrefixes checks each job prefix and synonym, the dropped
// prefixes, bare words and negation.
func TestJobQueryPrefixes(t *testing.T) {
	tests := []struct {
		query string
		want  []string
	}{
		{"", []string{"aa11", "bb22", "cc33"}},
		{"j:bb22", []string{"bb22"}},
		{"job:BB22", []string{"bb22"}},
		{"u:ann", []string{"aa11"}},
		{"user:cara", []string{"cc33"}},
		{"p:ops", []string{"bb22"}},
		{"state:error", []string{"bb22"}},
		{"type:load", []string{"bb22"}},
		{"error:quota", []string{"bb22"}},
		{"q:shakespeare", []string{"aa11"}},
		{`q:"group by"`, []string{"cc33"}},
		{"q:sao", []string{"cc33"}}, // accents ignored
		// Dropped prefixes are plain text now.
		{"id:bb22", nil},
		{"sql:select", nil},
		// A bare word searches ID, user, state, type, error and SQL.
		{"word shakes", []string{"aa11"}},
		{"quota", []string{"bb22"}},
		// Negation hides what it matches; only negated terms start from all.
		{"-u:ann", []string{"bb22", "cc33"}},
		{"-state:error -j:cc33", []string{"aa11"}},
		{"select -group", []string{"aa11"}},
		// An empty qualifier adds nothing while it is typed.
		{"j:", []string{"aa11", "bb22", "cc33"}},
		{"-past:", []string{"aa11", "bb22", "cc33"}},
	}
	for _, tc := range tests {
		got := jobIDs(ParseJobQuery(tc.query).Filter(searchRows(), searchNow))
		if !slices.Equal(got, tc.want) && (len(got) != 0 || len(tc.want) != 0) {
			t.Errorf("%q kept %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestJobQueryLabels(t *testing.T) {
	tests := []struct {
		query string
		want  []string
	}{
		{"l:team=data", []string{"aa11"}},
		{"label:TEAM=eng", []string{"aa11"}},
		{"l:env", []string{"aa11", "bb22"}},
		{"l:=stag", []string{"bb22"}},
		{"l:env=prod", []string{"aa11"}},
		{"l:team=prod", nil}, // key and value must hold on one label
		{"-l:env=prod", []string{"bb22", "cc33"}},
		{"-label:env", []string{"cc33"}},
		{"l:=", []string{"aa11", "bb22", "cc33"}}, // neither key nor value: ignored
		{"l:nokey", nil},
	}
	for _, tc := range tests {
		got := jobIDs(ParseJobQuery(tc.query).Filter(searchRows(), searchNow))
		if !slices.Equal(got, tc.want) && (len(got) != 0 || len(tc.want) != 0) {
			t.Errorf("%q kept %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestJobQueryWindowsFilterRows(t *testing.T) {
	tests := []struct {
		query string
		want  []string
	}{
		{"past:10h", []string{"aa11"}},
		{"past:30d", []string{"aa11", "bb22"}},
		{"between:30d-15d", []string{"bb22"}},
		{"between:15d-30d", []string{"bb22"}},
		{"-past:1d", []string{"bb22", "cc33"}},
		{"-between:30d-15d", []string{"aa11", "cc33"}},
		{"past:1d between:30d-15d", nil},
		{"past:30d u:bob", []string{"bb22"}},
		{"past:abc", []string{"aa11", "bb22", "cc33"}},
	}
	for _, tc := range tests {
		got := jobIDs(ParseJobQuery(tc.query).Filter(searchRows(), searchNow))
		if !slices.Equal(got, tc.want) && (len(got) != 0 || len(tc.want) != 0) {
			t.Errorf("%q kept %v, want %v", tc.query, got, tc.want)
		}
	}

	// A row without a creation time never fits a window.
	if ParseJobQuery("past:30d").Match(&JobRow{}, searchNow) {
		t.Error("a row without a time fits past:30d")
	}
}

func TestJobSearchHelp(t *testing.T) {
	help := JobSearchHelp()
	for _, want := range []string{
		"j: or job:", "u: or user:", "l: or label:", "q:", "p:", "state:", "type:", "error:", "past:", "between:",
		"-word hides", "Not used here: ds:, tb:, w:",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("job help lacks %q:\n%s", want, help)
		}
	}

	if strings.Contains(help, "sql:") || strings.Contains(help, "id:") || strings.Contains(help, "catalog") {
		t.Errorf("job help names a dropped prefix or the catalog:\n%s", help)
	}
}

// TestJobQueryIgnoresOtherKinds checks decision 3: a qualifier that
// describes no job is left out with a note, and the rest still runs.
func TestJobQueryIgnoresOtherKinds(t *testing.T) {
	q := ParseJobQuery("ds:x state:error")
	if got, want := jobIDs(q.Filter(searchRows(), searchNow)), jobIDs(ParseJobQuery("state:error").Filter(searchRows(), searchNow)); !slices.Equal(got, want) {
		t.Errorf("ds:x state:error kept %v, want %v", got, want)
	}

	if q.Note() != "ds: doesn't apply to jobs" {
		t.Errorf("note = %q", q.Note())
	}

	if n := ParseJobQuery("state:error l:env past:1d").Note(); n != "" {
		t.Errorf("job qualifiers gave the note %q", n)
	}
}

// TestJobQueryEndTime checks that a window keeps a job created before it and
// ended inside it, and that a row with neither time fails.
func TestJobQueryEndTime(t *testing.T) {
	ended := JobRow{Created: searchNow.Add(-40 * 24 * time.Hour), Ended: searchNow.Add(-20 * 24 * time.Hour)}
	q := ParseJobQuery("between:30d-15d")

	if !q.Match(&ended, searchNow) {
		t.Error("a job that ended in the window was dropped")
	}

	if q.Match(&JobRow{}, searchNow) {
		t.Error("a row without times fits the window")
	}

	// -between: hides by creation time only.
	if !ParseJobQuery("-between:30d-15d").Match(&ended, searchNow) {
		t.Error("-between: hid a job created before it")
	}

	runs := JobRowsFromRuns([]store.Run{{Started: searchNow.Add(-time.Hour), Elapsed: time.Minute}, {Started: searchNow}})
	if !runs[0].Ended.Equal(searchNow.Add(-59*time.Minute)) || !runs[1].Ended.IsZero() {
		t.Errorf("run end times = %v, %v", runs[0].Ended, runs[1].Ended)
	}
}

func TestJobQueryQualifiers(t *testing.T) {
	q := ParseJobQuery("orders u:ann -beta").Qualifiers()
	rows := []JobRow{{User: "ann", SQL: "nothing"}, {User: "bob", SQL: "orders"}}
	if got := q.Filter(rows, searchNow); len(got) != 1 || got[0].User != "ann" {
		t.Errorf("Qualifiers kept %+v", got)
	}
}

// TestHistoryUnchanged compares History's filter with results recorded on
// master a2fe1564 before the one grammar, over the same rows. The last
// group changed on purpose: a qualifier for another kind used to be bare
// text that matched nothing, and is now ignored.
func TestHistoryUnchanged(t *testing.T) {
	tests := []struct {
		query string
		want  []string
	}{
		{"", []string{"aa11", "bb22", "cc33"}},
		{"j:bb22", []string{"bb22"}},
		{"job:BB22", []string{"bb22"}},
		{"u:ann", []string{"aa11"}},
		{"p:ops", []string{"bb22"}},
		{"p:sales -state:running", []string{"aa11"}},
		{"state:error", []string{"bb22"}},
		{"type:load", []string{"bb22"}},
		{"error:quota", []string{"bb22"}},
		{"q:shakespeare", []string{"aa11"}},
		{"q:sao", []string{"cc33"}},
		{"word shakes", []string{"aa11"}},
		{"-u:ann", []string{"bb22", "cc33"}},
		{"select -group", []string{"aa11"}},
		{"l:team=data", []string{"aa11"}},
		{"l:env", []string{"aa11", "bb22"}},
		{"-l:env=prod", []string{"bb22", "cc33"}},
		{"-label:env", []string{"cc33"}},
		{"l:=", []string{"aa11", "bb22", "cc33"}},
		{"l:nokey", []string{}},
		{"past:10h", []string{"aa11"}},
		{"past:30d", []string{"aa11", "bb22"}},
		{"between:30d-15d", []string{"bb22"}},
		{"between:15d-30d", []string{"bb22"}},
		{"-past:1d", []string{"bb22", "cc33"}},
		{"-between:30d-15d", []string{"aa11", "cc33"}},
		{"past:1d between:30d-15d", []string{}},
		{"past:30d u:bob", []string{"bb22"}},
		{"past:abc", []string{"aa11", "bb22", "cc33"}},
		{"past:30d -l:env=prod", []string{"bb22"}},
		{"-past:30d -between:45d-35d", []string{}},
		{"past:45d -between:30d-15d", []string{"aa11", "cc33"}},
		{"between:45d-1h l:env", []string{"aa11", "bb22"}},
		{"sql:select", []string{}},
		{"id:bb22", []string{}},
		// Changed on purpose (master kept none of these).
		{"ds:x", []string{"aa11", "bb22", "cc33"}},
		{"tb:y state:done", []string{"aa11"}},
		{"w:fin", []string{"aa11", "bb22", "cc33"}},
	}
	for _, tc := range tests {
		got := jobIDs(ParseJobQuery(tc.query).Filter(searchRows(), searchNow))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q kept %v, want %v", tc.query, got, tc.want)
		}
	}
}

// windowJobs is a jobs.list fake that records each request and lists n jobs
// one minute apart, newest first, honoring the creation-time bounds.
type windowJobs struct {
	FakeBackend
	now time.Time
	n   int
	// extra are listed after the n jobs, under the same bounds.
	extra []*bigquery.JobListJobs

	mu   sync.Mutex
	seen []bq.JobFilter
}

func (w *windowJobs) ListJobs(_ context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	w.mu.Lock()
	w.seen = append(w.seen, f)
	w.mu.Unlock()

	var jobs []*bigquery.JobListJobs

	for i := range w.n {
		created := w.now.Add(-time.Duration(i) * time.Minute)
		if (!f.MinCreation.IsZero() && created.Before(f.MinCreation)) || (!f.MaxCreation.IsZero() && created.After(f.MaxCreation)) {
			continue
		}

		jobs = append(jobs, &bigquery.JobListJobs{
			JobReference: &bigquery.JobReference{ProjectId: f.Project, JobId: "job_" + strconv.Itoa(i)},
			State:        "DONE",
			Statistics:   &bigquery.JobStatistics{CreationTime: created.UnixMilli()},
		})
	}

	for _, j := range w.extra {
		created := time.UnixMilli(j.Statistics.CreationTime)
		if (!f.MinCreation.IsZero() && created.Before(f.MinCreation)) || (!f.MaxCreation.IsZero() && created.After(f.MaxCreation)) {
			continue
		}

		jobs = append(jobs, j)
	}

	start, _ := strconv.Atoi(f.PageToken)
	end := min(start+f.Limit, len(jobs))
	page := &bq.JobPage{Jobs: jobs[min(start, end):end]}

	if end < len(jobs) {
		page.NextPageToken = strconv.Itoa(end)
	}

	return page, nil
}

func (w *windowJobs) filters() []bq.JobFilter {
	w.mu.Lock()
	defer w.mu.Unlock()

	return slices.Clone(w.seen)
}

func newWindowHistory(t *testing.T, be *windowJobs) (*History, *uiLoop, func()) {
	t.Helper()

	l := newUILoop(t)
	changed := make(chan struct{}, 4096)
	h := NewHistory(be, l.post, func() { changed <- struct{}{} })
	h.now = func() time.Time { return be.now }

	waitIdle := func() {
		t.Helper()

		deadline := time.After(10 * time.Second)

		for {
			var busy bool

			l.do(func() { busy = h.Loading() })

			if !busy {
				return
			}

			select {
			case <-changed:
			case <-deadline:
				t.Fatal("history did not settle")
			}
		}
	}

	return h, l, waitIdle
}

// TestHistoryWindowReachesJobsList checks that a search's time window goes
// to jobs.list as minCreationTime and maxCreationTime on every page, and
// that the loaded rows are filtered with the same bounds.
func TestHistoryWindowReachesJobsList(t *testing.T) {
	be := &windowJobs{now: searchNow, n: 3 * HistoryPage}
	h, l, waitIdle := newWindowHistory(t, be)

	// Before the first load a window is only recorded.
	l.do(func() {
		if h.SetWindow(ParseJobQuery("past:1h").Window()) {
			t.Error("SetWindow fetched before the history loaded")
		}
	})

	if n := len(be.filters()); n != 0 {
		t.Fatalf("%d fetches before Reload", n)
	}

	l.do(func() { h.Reload("p", true) })
	waitIdle()

	q := ParseJobQuery("between:100m-30m")

	var refetched bool

	l.do(func() { refetched = h.SetWindow(q.Window()) })
	waitIdle()

	// The same window again does not refetch.
	l.do(func() {
		if h.SetWindow(q.Window()) {
			t.Error("an unchanged window refetched")
		}
	})

	for {
		var more bool

		l.do(func() { more = h.CanLoadMore() })

		if !more {
			break
		}

		l.do(h.LoadMore)
		waitIdle()
	}

	seen := be.filters()
	if !refetched || len(seen) < 3 {
		t.Fatalf("refetched=%v, %d fetches", refetched, len(seen))
	}

	if f := seen[0]; !f.MinCreation.Equal(searchNow.Add(-time.Hour)) || !f.MaxCreation.IsZero() {
		t.Errorf("past:1h fetch = %v..%v", f.MinCreation, f.MaxCreation)
	}

	wantMin, wantMax := searchNow.Add(-100*time.Minute), searchNow.Add(-30*time.Minute)
	for i, f := range seen[1:] {
		if !f.MinCreation.Equal(wantMin) || !f.MaxCreation.Equal(wantMax) {
			t.Errorf("between fetch %d = %v..%v, want %v..%v", i+1, f.MinCreation, f.MaxCreation, wantMin, wantMax)
		}
	}

	var rows, kept []JobRow

	l.do(func() { rows, kept = h.Rows(), h.Filter(q) })

	// Minutes 30..100 inclusive: 71 jobs, all within the bounds.
	if len(rows) != 71 || len(kept) != 71 {
		t.Errorf("loaded %d rows, filter kept %d; want 71", len(rows), len(kept))
	}

	// A window no time fits lists nothing and calls nothing.
	before := len(be.filters())

	l.do(func() { h.SetWindow(ParseJobQuery("past:1d between:30d-15d").Window()) })
	waitIdle()
	l.do(func() { rows = h.Rows() })

	if len(be.filters()) != before || len(rows) != 0 {
		t.Errorf("empty window: %d new fetches, %d rows", len(be.filters())-before, len(rows))
	}
}

// TestHistoryUnchangedWithEndTimes runs History end to end, through
// jobs.list pages that honor the creation bounds, over jobs that have end
// times. A job created before a window and ended inside it would pass the
// end-time half of the window rule, but jobs.list never returns it to
// History, so History keeps master's creation-time results.
func TestHistoryUnchangedWithEndTimes(t *testing.T) {
	day := 24 * time.Hour
	job := func(id string, created, ended time.Duration) *bigquery.JobListJobs {
		st := &bigquery.JobStatistics{CreationTime: searchNow.Add(-created).UnixMilli(), StartTime: searchNow.Add(-created).UnixMilli()}
		if ended > 0 {
			st.EndTime = searchNow.Add(-ended).UnixMilli()
		}

		return &bigquery.JobListJobs{JobReference: &bigquery.JobReference{ProjectId: "p", JobId: id}, State: "DONE", Statistics: st}
	}
	extra := []*bigquery.JobListJobs{
		job("x", 40*day, 20*day), // created before between:30d-15d, ended inside it
		job("y", 20*day, 20*day-time.Hour),
		job("z", 5*day, 0), // still running
	}

	// Master filtered by creation time only; these are its results.
	for query, want := range map[string][]string{
		"":                          {"x", "y", "z"},
		"between:30d-15d":           {"y"},
		"past:30d":                  {"y", "z"},
		"past:45d -between:30d-15d": {"x", "z"},
		"-past:1d":                  {"x", "y", "z"},
		"past:45d -between:45d-35d": {"y", "z"},
	} {
		be := &windowJobs{now: searchNow, extra: extra}
		h, l, waitIdle := newWindowHistory(t, be)
		q := ParseJobQuery(query)

		l.do(func() {
			h.SetWindow(q.Window())
			h.Reload("p", true)
		})
		waitIdle()

		var kept []JobRow

		l.do(func() { kept = h.Filter(q) })

		var got []string
		for _, r := range kept {
			got = append(got, r.Ref.JobID)
		}

		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("%q kept %v, want %v", query, got, want)
		}

		if len(kept) > 0 && query == "" && kept[0].Ended.IsZero() {
			t.Errorf("listed rows carry no end time: %+v", kept[0])
		}
	}
}

// TestJobRowUnknownCreationTime: a job without a creation time has a zero
// Created, not 1970-01-01, so time windows treat it as unknown (a
// -between: window reads its end time instead) and the cut note takes its
// bound from the oldest job that has a creation time.
func TestJobRowUnknownCreationTime(t *testing.T) {
	job := func(created, ended int64) *bigquery.Job {
		return &bigquery.Job{
			JobReference: &bigquery.JobReference{ProjectId: "p", Location: "US", JobId: "j"},
			Status:       &bigquery.JobStatus{State: "DONE"},
			Statistics:   &bigquery.JobStatistics{CreationTime: created, EndTime: ended},
		}
	}

	ended := searchNow.Add(-time.Hour).UnixMilli()

	row := JobRowFromJob(job(0, ended))
	if !row.Created.IsZero() {
		t.Fatalf("CreationTime 0 gave Created %s, want zero", row.Created.UTC().Format(time.RFC3339))
	}

	if known := JobRowFromJob(job(ended, ended)); !known.Created.Equal(time.UnixMilli(ended)) {
		t.Fatalf("control: Created %v, want %v", known.Created, time.UnixMilli(ended))
	}

	// Its primary time is its end: a -between: window over the end hides
	// it, one over neither time keeps it (control).
	if got := ParseJobQuery("-between:2d-0d").Filter([]JobRow{row}, searchNow); len(got) != 0 {
		t.Errorf("-between: over its end time kept a job with no creation time")
	}

	if got := ParseJobQuery("-between:30d-7d").Filter([]JobRow{row}, searchNow); len(got) != 1 {
		t.Errorf("control: -between: over neither time hid the job")
	}

	older := JobRowFromJob(job(searchNow.Add(-48*time.Hour).UnixMilli(), ended))
	h := &History{cut: true, window: ParseJobQuery("past:30d").Window(), rows: []JobRow{older, row}}

	bound := older.Created.Local().Format("2006-01-02 15:04")
	if short, tip := h.CutNote(); short != "cut at "+bound || !strings.Contains(tip, bound) {
		t.Errorf("cut note = %q / %q, want the bound %s", short, tip, bound)
	}

	h.rows = []JobRow{row}
	if short, tip := h.CutNote(); short != "cut" || strings.Contains(tip, "1970") || strings.Contains(tip, "0001") {
		t.Errorf("cut note without creation times = %q / %q", short, tip)
	}
}

// TestHistoryWindowCutNote crosses MaxHistoryRows with a time window: the
// note names the cut bound; under the cap, and without a window, there is
// no note.
func TestHistoryWindowCutNote(t *testing.T) {
	run := func(t *testing.T, n int, window string) (string, string, []JobRow) {
		t.Helper()

		be := &windowJobs{now: searchNow, n: n}
		h, l, waitIdle := newWindowHistory(t, be)

		l.do(func() {
			h.SetWindow(ParseJobQuery(window).Window())
			h.Reload("p", true)
		})
		waitIdle()

		for {
			var more bool

			l.do(func() { more = h.CanLoadMore() })

			if !more {
				break
			}

			l.do(h.LoadMore)
			waitIdle()
		}

		var (
			short, tip string
			rows       []JobRow
		)

		l.do(func() { short, tip = h.CutNote(); rows = h.Rows() })

		return short, tip, rows
	}

	short, tip, rows := run(t, MaxHistoryRows+1, "past:30d")
	if len(rows) != MaxHistoryRows {
		t.Fatalf("loaded %d rows", len(rows))
	}

	bound := rows[len(rows)-1].Created.Local().Format("2006-01-02 15:04")
	if short != "cut at "+bound || !strings.Contains(tip, bound) || !strings.Contains(tip, "1,000") {
		t.Errorf("cut note = %q / %q, want the bound %s", short, tip, bound)
	}

	if short, _, rows := run(t, MaxHistoryRows, "past:30d"); short != "" || len(rows) != MaxHistoryRows {
		t.Errorf("at the cap: note %q, %d rows", short, len(rows))
	}

	if short, _, _ := run(t, MaxHistoryRows+1, ""); short != "" {
		t.Errorf("no window: note %q", short)
	}
}

func TestJobQueryStateFilterAndHelpers(t *testing.T) {
	tests := []struct {
		query      string
		wantStates []string
		impossible bool
		hasUser    bool
		hasClient  bool
	}{
		{"", nil, false, false, false},
		{"past:1d", nil, false, false, false},
		{"between:7d-1d", nil, false, false, false},
		{"-past:1d", nil, false, false, true},
		{"u:ann", nil, false, true, true},
		{"-u:ann", nil, false, false, true},
		{"state:running", []string{"running"}, false, false, true},
		{"state:run", []string{"running"}, false, false, true},
		{"state:pending", []string{"pending"}, false, false, true},
		{"state:done", []string{"done"}, false, false, true},
		{"state:error", []string{"done"}, false, false, true},
		{"error:quota", []string{"done"}, false, false, true},
		{"-state:done", nil, false, false, true}, // error jobs have BQ state DONE
		{"-state:done -state:error", []string{"pending", "running"}, false, false, true},
		{"-state:running", []string{"pending", "done"}, false, false, true},
		{"-state:pending", []string{"running", "done"}, false, false, true},
		{"state:running state:error", nil, true, false, true},
		{"state:running error:quota", nil, true, false, true},
		{"state:done -state:done", nil, true, false, true},
		{"state:unknown", nil, true, false, true},
	}

	for _, tc := range tests {
		q := ParseJobQuery(tc.query)
		gotStates, gotImp := q.StateFilter()
		if !slices.Equal(gotStates, tc.wantStates) || gotImp != tc.impossible {
			t.Errorf("%q StateFilter() = (%v, %v), want (%v, %v)", tc.query, gotStates, gotImp, tc.wantStates, tc.impossible)
		}

		if got := q.HasUserFilter(); got != tc.hasUser {
			t.Errorf("%q HasUserFilter() = %v, want %v", tc.query, got, tc.hasUser)
		}

		if got := q.HasClientFilter(); got != tc.hasClient {
			t.Errorf("%q HasClientFilter() = %v, want %v", tc.query, got, tc.hasClient)
		}
	}
}

// deepSearchJobs serves total jobs newest first where only targetIdx belongs to
// targetUser (and every job carries state), recording each ListJobs filter.
type deepSearchJobs struct {
	FakeBackend
	total      int
	targetIdx  int
	targetUser string
	now        time.Time

	mu   sync.Mutex
	seen []bq.JobFilter
}

func (d *deepSearchJobs) ListJobs(_ context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	d.mu.Lock()
	d.seen = append(d.seen, f)
	d.mu.Unlock()

	start, _ := strconv.Atoi(f.PageToken)
	limit := f.Limit
	if limit <= 0 {
		limit = HistoryPage
	}

	end := min(start+limit, d.total)
	page := &bq.JobPage{}

	for i := start; i < end; i++ {
		user := "other@example.com"
		if i == d.targetIdx {
			user = d.targetUser
		}

		page.Jobs = append(page.Jobs, &bigquery.JobListJobs{
			JobReference: &bigquery.JobReference{ProjectId: f.Project, JobId: "job_" + strconv.Itoa(i)},
			UserEmail:    user,
			State:        "DONE",
			Statistics:   &bigquery.JobStatistics{CreationTime: d.now.Add(-time.Duration(i) * time.Minute).UnixMilli()},
		})
	}

	if end < d.total {
		page.NextPageToken = strconv.Itoa(end)
	}

	return page, nil
}

func (d *deepSearchJobs) filters() []bq.JobFilter {
	d.mu.Lock()
	defer d.mu.Unlock()

	return slices.Clone(d.seen)
}

// TestHistoryDeepSearchAndSearchMore checks that a user search scans past
// MaxHistoryRows with pruned memory, sends HistorySearchPage and
// HistoryJobFields, pauses at MaxSearchScanRows with an Enter hint, and
// continues scanning older jobs on SearchMore (Enter).
func TestHistoryDeepSearchAndSearchMore(t *testing.T) {
	be := &deepSearchJobs{
		total:      MaxSearchScanRows + 2000,
		targetIdx:  MaxSearchScanRows + 500, // beyond first 5,000 scan burst
		targetUser: "alice@example.com",
		now:        searchNow,
	}

	l := newUILoop(t)
	changed := make(chan struct{}, 4096)
	h := NewHistory(be, l.post, func() { changed <- struct{}{} })
	h.now = func() time.Time { return searchNow }

	waitIdle := func() {
		t.Helper()

		deadline := time.After(10 * time.Second)

		for {
			var busy bool

			l.do(func() { busy = h.Loading() })

			if !busy {
				return
			}

			select {
			case <-changed:
			case <-deadline:
				t.Fatal("history did not settle")
			}
		}
	}

	// Load page 1 unfiltered, then search for alice.
	l.do(func() { h.Reload("p", true) })
	waitIdle()

	q := ParseJobQuery("u:alice")
	l.do(func() { h.SetQuery(q) })

	for {
		var more bool

		l.do(func() { more = h.CanLoadMore() })

		if !more {
			break
		}

		l.do(h.LoadMore)
		waitIdle()
	}

	var (
		rows        []JobRow
		scanned     int
		canOlder    bool
		emptyNote   string
		cutShort    string
		filterLimit int
		filterFlds  string
	)

	l.do(func() {
		rows = h.Filter(q)
		scanned = h.Scanned()
		canOlder = h.CanScanOlder()
		emptyNote = h.EmptyNote(len(rows), true)
		cutShort, _ = h.CutNote()
	})

	seen := be.filters()
	if len(seen) < 2 {
		t.Fatalf("expected multiple fetches, got %d", len(seen))
	}

	filterLimit, filterFlds = seen[1].Limit, seen[1].Fields
	if filterLimit != HistorySearchPage || filterFlds != bq.HistoryJobFields {
		t.Errorf("search fetch limit=%d fields=%q, want %d and HistoryJobFields", filterLimit, filterFlds, HistorySearchPage)
	}

	if len(rows) != 0 || scanned < MaxSearchScanRows || !canOlder || !strings.Contains(emptyNote, "Press Enter to search older") || cutShort == "" {
		t.Fatalf("after first scan burst: rows=%d scanned=%d canOlder=%v note=%q cut=%q", len(rows), scanned, canOlder, emptyNote, cutShort)
	}

	// Pressing Enter (SearchMore) extends the scan budget and finds alice's job.
	l.do(func() {
		if !h.SearchMore() {
			t.Error("SearchMore() = false when older pages exist")
		}
	})
	waitIdle()

	for {
		var more bool

		l.do(func() {
			more = len(h.Filter(q)) == 0 && h.CanLoadMore()
		})

		if !more {
			break
		}

		l.do(h.LoadMore)
		waitIdle()
	}

	l.do(func() { rows = h.Filter(q) })
	if len(rows) != 1 || rows[0].User != "alice@example.com" || rows[0].Ref.JobID != "job_"+strconv.Itoa(be.targetIdx) {
		t.Fatalf("after SearchMore: rows = %+v, want alice's job", rows)
	}

	// Clearing the filter after a pruned deep scan reloads from page 1.
	beforeClear := len(be.filters())
	l.do(func() {
		if !h.SetQuery(ParseJobQuery("")) {
			t.Error("clearing filter after deep scan did not reload")
		}
	})
	waitIdle()

	if len(be.filters()) != beforeClear+1 {
		t.Errorf("expected 1 reload after clearing filter, got %d", len(be.filters())-beforeClear)
	}
}

// TestHistoryStateFilterPushdownAndMyJobsHint checks that state: and error:
// forward stateFilter to jobs.list when more pages exist on the server, skip
// redundant refetches when the listing is already complete, skip jobs.list on
// impossible states, and hint to switch to Project jobs for u: in My jobs.
func TestHistoryStateFilterPushdownAndMyJobsHint(t *testing.T) {
	// Paged listing (more pages on server): state:running pushes stateFilter.
	paged := &deepSearchJobs{total: 200, targetIdx: -1, now: searchNow}
	l := newUILoop(t)
	changed := make(chan struct{}, 64)
	h := NewHistory(paged, l.post, func() { changed <- struct{}{} })

	waitIdle := func() {
		deadline := time.After(5 * time.Second)
		for {
			var busy bool
			l.do(func() { busy = h.Loading() })
			if !busy {
				return
			}
			select {
			case <-changed:
			case <-deadline:
				t.Fatal("history did not settle")
			}
		}
	}

	l.do(func() { h.Reload("p", true) })
	waitIdle()

	l.do(func() {
		if !h.SetQuery(ParseJobQuery("state:running")) {
			t.Error("SetQuery(state:running) on paged history did not refetch")
		}
	})
	waitIdle()

	seen := paged.filters()
	if got := seen[len(seen)-1].States; !slices.Equal(got, []string{"running"}) {
		t.Errorf("state:running sent States=%v, want [running]", got)
	}

	// Impossible state skips jobs.list completely.
	before := len(paged.filters())
	l.do(func() { h.SetQuery(ParseJobQuery("state:running state:error")) })
	waitIdle()

	if len(paged.filters()) != before {
		t.Errorf("impossible state called jobs.list (%d calls)", len(paged.filters())-before)
	}

	// Complete listing (all jobs already in memory): state:done filters in
	// place without refetching, and u: in My jobs hints to switch to Project jobs.
	small := &deepSearchJobs{total: 5, targetIdx: -1, now: searchNow}
	h2 := NewHistory(small, l.post, func() { changed <- struct{}{} })
	waitIdle2 := func() {
		deadline := time.After(5 * time.Second)
		for {
			var busy bool
			l.do(func() { busy = h2.Loading() })
			if !busy {
				return
			}
			select {
			case <-changed:
			case <-deadline:
				t.Fatal("history2 did not settle")
			}
		}
	}

	l.do(func() { h2.Reload("p", false) })
	waitIdle2()

	beforeSmall := len(small.filters())
	l.do(func() {
		if h2.SetQuery(ParseJobQuery("state:done")) {
			t.Error("SetQuery(state:done) on complete listing refetched unnecessarily")
		}
	})
	if len(small.filters()) != beforeSmall {
		t.Errorf("complete listing made %d extra calls", len(small.filters())-beforeSmall)
	}

	l.do(func() { h2.SetQuery(ParseJobQuery("u:alice")) })
	waitIdle2()

	var note string
	l.do(func() { note = h2.EmptyNote(0, true) })
	if !strings.Contains(note, "Project jobs") {
		t.Errorf("My jobs u: empty note = %q, want hint about Project jobs", note)
	}
}
