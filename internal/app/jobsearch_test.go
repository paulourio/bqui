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
	"github.com/paulourio/bqui/internal/search"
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

func TestParseAgeAndWindows(t *testing.T) {
	day := 24 * time.Hour
	ages := []struct {
		in   string
		want time.Duration
		ok   bool
	}{
		{"10m", 10 * time.Minute, true},
		{"10h", 10 * time.Hour, true},
		{"30d", 30 * day, true},
		{"2w", 14 * day, true},
		{"0h", 0, true},
		{"", 0, false},
		{"h", 0, false},
		{"10", 0, false},
		{"10y", 0, false},
		{"abc", 0, false},
		{"1.5h", 0, false},
		{"-3d", 0, false},
		{"+3d", 0, false},
		// The bound: just under it stays, past it is cut to MaxJobAge,
		// and digits that overflow are malformed.
		{"399d", 399 * day, true},
		{"400d", MaxJobAge, true},
		{"401d", MaxJobAge, true},
		{"99999999m", MaxJobAge, true},
		{"99999999999999999999d", 0, false},
	}
	for _, tc := range ages {
		got, ok := parseAge(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseAge(%q) = %v %v, want %v %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	windows := []struct {
		query string
		want  JobWindow
	}{
		{"past:10h", JobWindow{Since: 10 * time.Hour}},
		{"past:30d", JobWindow{Since: 30 * day}},
		{"between:30d-15d", JobWindow{Since: 30 * day, Until: 15 * day}},
		{"between:15d-30d", JobWindow{Since: 30 * day, Until: 15 * day}}, // reversed
		{"between:2w-0d", JobWindow{Since: 14 * day}},
		{"-past:1d", JobWindow{Until: day}},
		{"past:30d past:2d", JobWindow{Since: 2 * day}},
		{"past:30d between:60d-10d", JobWindow{Since: 30 * day, Until: 10 * day}},
		// Malformed or empty windows add nothing while they are typed.
		{"past:abc", JobWindow{}},
		{"past:0h", JobWindow{}},
		{"past:", JobWindow{}},
		{"between:30d-", JobWindow{}},
		{"between:30d", JobWindow{}},
		{"between:0d-0d", JobWindow{}},
		{"-between:30d-15d", JobWindow{}}, // loaded rows only
	}
	for _, tc := range windows {
		if got := ParseJobQuery(tc.query).Window(); got != tc.want {
			t.Errorf("%q window = %+v, want %+v", tc.query, got, tc.want)
		}
	}

	if !(JobWindow{Since: day, Until: 15 * day}).Empty() || (JobWindow{Since: 30 * day, Until: 15 * day}).Empty() {
		t.Error("Empty misreads a window")
	}

	lo, hi := JobWindow{Since: 30 * day, Until: 15 * day}.Bounds(searchNow)
	if !lo.Equal(searchNow.Add(-30*day)) || !hi.Equal(searchNow.Add(-15*day)) {
		t.Errorf("Bounds = %v %v", lo, hi)
	}

	if lo, hi := (JobWindow{}).Bounds(searchNow); !lo.IsZero() || !hi.IsZero() {
		t.Errorf("zero window Bounds = %v %v", lo, hi)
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
	for name, s := range map[string]search.Schema{"job": JobGrammar(), "explorer": ExplorerGrammar} {
		if missing := search.Undocumented(s); len(missing) > 0 {
			t.Errorf("undocumented %s prefixes: %v", name, missing)
		}
	}

	help := JobSearchHelp()
	for _, want := range []string{"j: or job:", "u: or user:", "l: or label:", "q:", "p:", "state:", "type:", "error:", "past:", "between:", "jobs only", "-word hides"} {
		if !strings.Contains(help, want) {
			t.Errorf("job help lacks %q:\n%s", want, help)
		}
	}

	for line := range strings.SplitSeq(help, "\n") {
		if (strings.HasPrefix(line, "past:  ") || strings.HasPrefix(line, "between:  ")) && !strings.Contains(line, "(jobs only)") {
			t.Errorf("help line %q does not say jobs only", line)
		}
	}

	if strings.Contains(help, "sql:") || strings.Contains(help, "id:") {
		t.Errorf("job help names a dropped prefix:\n%s", help)
	}
}

// windowJobs is a jobs.list fake that records each request and lists n jobs
// one minute apart, newest first, honoring the creation-time bounds.
type windowJobs struct {
	FakeBackend
	now time.Time
	n   int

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
