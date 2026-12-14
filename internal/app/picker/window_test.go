package picker

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"
	"google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/search"
	"github.com/paulourio/bqui/internal/store"
)

var windowNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func daysAgo(n int) time.Time { return windowNow.Add(-time.Duration(n) * 24 * time.Hour) }

// listedJob is one job the fake jobs.list knows.
type listedJob struct {
	id      string
	created time.Time
	labels  map[string]string
}

// recordingJobs is a jobs.list fake that records each filter and lists the
// jobs whose creation time is within its bounds, a page at a time. With
// endless set, every page says more pages follow.
type recordingJobs struct {
	app.JobsBackend
	jobs    []listedJob
	endless bool

	mu   sync.Mutex
	seen []bq.JobFilter
}

func (r *recordingJobs) ListJobs(_ context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	r.mu.Lock()
	r.seen = append(r.seen, f)
	r.mu.Unlock()

	page := &bq.JobPage{}
	for _, j := range r.jobs {
		if (!f.MinCreation.IsZero() && j.created.Before(f.MinCreation)) || (!f.MaxCreation.IsZero() && j.created.After(f.MaxCreation)) {
			continue
		}
		page.Jobs = append(page.Jobs, &bigquery.JobListJobs{
			JobReference:  &bigquery.JobReference{ProjectId: "synthetic", JobId: j.id},
			State:         "DONE",
			Configuration: &bigquery.JobConfiguration{JobType: "QUERY", Labels: j.labels},
			Statistics:    &bigquery.JobStatistics{CreationTime: j.created.UnixMilli()},
		})
	}
	if r.endless {
		n, _ := strconv.Atoi(f.PageToken)
		page.NextPageToken = strconv.Itoa(n + 1)
	}
	return page, nil
}

func (r *recordingJobs) filters() []bq.JobFilter {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// reportedCase is the session of the reported bug: jobs.list knows A and B
// (20 days old, key=val and key=other) and D (5 days, key=val); History
// loaded C (created 40 days ago, ended 20 days ago, key=val); and one local
// run, local1, ran 20 days ago.
func reportedCase(t *testing.T) (*Session, chan Update, *recordingJobs) {
	t.Helper()

	db, err := store.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db})
	if err != nil {
		t.Fatal(err)
	}

	if err := db.RecordRun(t.Context(), store.Run{
		Started: daysAgo(20), Project: "synthetic", JobID: "local1", SQL: "SELECT 1", State: "done", Elapsed: time.Minute,
	}); err != nil {
		t.Fatal(err)
	}

	api := &recordingJobs{jobs: []listedJob{
		{"A", daysAgo(20), map[string]string{"key": "val"}},
		{"B", daysAgo(20), map[string]string{"key": "other"}},
		{"D", daysAgo(5), map[string]string{"key": "val"}},
	}}
	loaded := []app.JobRow{{
		Ref: bq.JobRef{Project: "synthetic", JobID: "C"}, State: "done", Type: "QUERY",
		Created: daysAgo(40), Ended: daysAgo(20), Labels: map[string]string{"key": "val"},
	}}
	dataset := app.ExplorerEntry{Info: app.ObjectInfo{
		Kind: app.KindDataset, Project: "synthetic", Dataset: "keyed", Labels: map[string]string{"key": "val"},
		Created: daysAgo(20),
	}}
	older := app.ExplorerEntry{Info: app.ObjectInfo{
		Kind: app.KindDataset, Project: "synthetic", Dataset: "keyed_old", Labels: map[string]string{"key": "val"},
		Created: daysAgo(40),
	}}

	updates := make(chan Update, 64)
	s := New(Options{
		Workspace: ws, Jobs: api, Filter: bq.JobFilter{Project: "synthetic"}, Loaded: loaded,
		Explorer: app.ExplorerSnapshot{Objects: []app.ExplorerEntry{dataset, older}},
		Now:      func() time.Time { return windowNow },
	}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	return s, updates, api
}

// TestTelescopeReportedWindowAndLabel is the reported case:
// "between:30d-15d l:key=val" with only Jobs checked found nothing.
func TestTelescopeReportedWindowAndLabel(t *testing.T) {
	s, updates, api := reportedCase(t)
	prompt := "between:30d-15d l:key=val"

	u := runSessionSearch(t, s, updates, Request{Prompt: prompt, Mode: All, Sources: Jobs})
	if got := hitNames(u, Jobs); !slices.Equal(got, []string{"A", "C"}) {
		t.Errorf("jobs = %v, want [A C] (%s)", got, u.Note)
	}

	if seen := api.filters(); len(seen) != 1 || !seen[0].MinCreation.Equal(daysAgo(30)) || !seen[0].MaxCreation.Equal(daysAgo(15)) {
		t.Errorf("jobs.list filters = %+v", seen)
	}

	// Negative controls.
	u = runSessionSearch(t, s, updates, Request{Prompt: "between:30d-15d l:key=nomatch", Mode: All, Sources: Jobs})
	if len(hitNames(u, Jobs)) != 0 {
		t.Errorf("l:key=nomatch kept %v", hitNames(u, Jobs))
	}

	// The catalog applies the window to each labeled dataset's own time.
	u = runSessionSearch(t, s, updates, Request{Prompt: prompt, Mode: All, Sources: Catalog})
	if len(u.Hits) != 1 || u.Hits[0].Object.Dataset != "keyed" {
		t.Errorf("catalog only: %+v, want keyed (%s)", u.Hits, u.Note)
	}

	// The control for that: both labeled datasets are found without the
	// window.
	u = runSessionSearch(t, s, updates, Request{Prompt: "l:key=val", Mode: All, Sources: Catalog})
	if len(u.Hits) != 2 {
		t.Errorf("catalog without a window: %d hits (%s)", len(u.Hits), u.Note)
	}

	// The local run has no labels: a negated label keeps it, a positive one
	// drops it.
	u = runSessionSearch(t, s, updates, Request{Prompt: "between:30d-15d -l:key=other", Mode: All, Sources: Jobs})
	if got := hitNames(u, Jobs); !slices.Equal(got, []string{"A", "C", "local1"}) {
		t.Errorf("-l:key=other jobs = %v", got)
	}

	// Null control: the grammar Telescope had before this change read both
	// terms as bare words, which no row holds.
	old := search.Schema{
		Fields:  []string{"p", "ds", "tb", "j", "u", "q", "w"},
		Aliases: map[string]string{"job": "j", "user": "u"},
		Default: app.ExplorerGrammar.Default,
	}
	q := search.Parse(prompt, old)
	rows := append(slices.Clone(s.opts.Loaded), app.JobRow{Ref: bq.JobRef{JobID: "A"}, Labels: map[string]string{"key": "val"}, Created: daysAgo(20)})
	for _, r := range rows {
		if q.Match(&r) {
			t.Errorf("the old grammar matched %s", r.Ref.JobID)
		}
	}
}

// TestTelescopeJobsRefetchPerWindow checks the jobs.list calls: one per
// distinct window, cut to windowPages pages, none for an empty window, and
// a slow fetch cancelled when the window changes.
// TestTelescopeTypingAWindow types a window one key at a time, as a user
// edits it: only the window left standing reaches jobs.list, the cleared
// window reuses the first fetch, and an earlier window comes back from the
// previous fetch.
func TestTelescopeTypingAWindow(t *testing.T) {
	api := &recordingJobs{jobs: []listedJob{{"A", daysAgo(2), nil}}}
	updates := make(chan Update, 256)
	s := New(Options{Jobs: api, Filter: bq.JobFilter{Project: "synthetic"}, Now: func() time.Time { return windowNow }},
		func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	runSessionSearch(t, s, updates, Request{Prompt: "", Mode: All, Sources: Jobs})
	runSessionSearch(t, s, updates, Request{Prompt: "past:30d", Mode: All, Sources: Jobs})
	if n := len(api.filters()); n != 2 {
		t.Fatalf("the first window made %d calls in all, want 2", n)
	}

	for _, p := range []string{"past:30", "past:3", "past:", "past:7"} {
		s.Search(Request{Prompt: p, Mode: All, Sources: Jobs})
	}
	runSessionSearch(t, s, updates, Request{Prompt: "past:7d", Mode: All, Sources: Jobs})

	seen := api.filters()
	if len(seen) != 3 || !seen[2].MinCreation.Equal(daysAgo(7)) {
		t.Fatalf("typing made calls %+v, want one more, for past:7d", seen)
	}

	// The cleared window and the previous window reuse their fetches.
	runSessionSearch(t, s, updates, Request{Prompt: "", Mode: All, Sources: Jobs})
	runSessionSearch(t, s, updates, Request{Prompt: "past:7d", Mode: All, Sources: Jobs})
	if n := len(api.filters()); n != 3 {
		t.Errorf("returning to known windows made %d calls in all, want 3", n)
	}
}

func TestTelescopeJobsRefetchPerWindow(t *testing.T) {
	api := &recordingJobs{jobs: []listedJob{{"A", daysAgo(2), nil}}, endless: true}
	updates := make(chan Update, 64)
	s := New(Options{Jobs: api, Filter: bq.JobFilter{Project: "synthetic"}, Now: func() time.Time { return windowNow }},
		func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	search := func(p string) Update {
		return runSessionSearch(t, s, updates, Request{Prompt: p, Mode: All, Sources: Jobs})
	}

	search("past:3d")
	search("past:3d A")
	if n := len(api.filters()); n != windowPages {
		t.Fatalf("one window made %d calls, want %d (its page cap)", n, windowPages)
	}

	u := search("between:7d-1d")
	seen := api.filters()
	if n := len(seen); n != 2*windowPages {
		t.Fatalf("a second window made %d calls in all", n)
	}
	if f := seen[windowPages]; !f.MinCreation.Equal(daysAgo(7)) || !f.MaxCreation.Equal(daysAgo(1)) {
		t.Errorf("second window bounds = %v..%v", f.MinCreation, f.MaxCreation)
	}
	if !strings.Contains(u.Note, "Remote History coverage is partial") {
		t.Errorf("cut fetch note = %q", u.Note)
	}

	// No time fits past:1d between:7d-2d: no call.
	search("past:1d between:7d-2d")
	if n := len(api.filters()); n != 2*windowPages {
		t.Errorf("an empty window called jobs.list (%d calls)", n)
	}

	// A slow fetch is cancelled when the window changes.
	slow := &waitingJobs{seen: make(chan bq.JobFilter, 4), stopped: make(chan struct{})}
	s2 := New(Options{Jobs: slow, Filter: bq.JobFilter{Project: "synthetic"}, Now: func() time.Time { return windowNow }}, func(Update) {})
	t.Cleanup(func() { s2.Close(); <-s2.Done() })
	s2.Search(Request{Prompt: "past:3d", Mode: All, Sources: Jobs})

	select {
	case <-slow.seen:
	case <-time.After(3 * time.Second):
		t.Fatal("the slow fetch never started")
	}

	s2.Search(Request{Prompt: "past:5d", Mode: All, Sources: Jobs})

	select {
	case <-slow.stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("a new window did not cancel the slow fetch")
	}
}

// TestTelescopeFilesWindowsAndLabels checks saved queries against windows
// (by modification time) and labels (from their headers).
func TestTelescopeFilesWindowsAndLabels(t *testing.T) {
	f := newLibraryFixture(t)
	lib := f.workspace.Library()
	wb, err := lib.CreateWorkbook("finance", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	for _, q := range []struct {
		name, body string
		age        time.Duration
	}{
		{"fresh", "SELECT 1", time.Hour},
		{"stale", "SELECT 2", 10 * 24 * time.Hour},
		{"labeled", "/* bqui\n[labels]\nteam = \"data\"\n*/\nSELECT 3", 10 * 24 * time.Hour},
	} {
		path := filepath.Join(wb.Path, q.name+".sql")
		if err := os.WriteFile(path, []byte(q.body), 0o600); err != nil {
			t.Fatal(err)
		}
		when := time.Now().Add(-q.age)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}

	names := func(u Update) []string {
		var out []string
		for _, h := range u.Hits {
			if h.Key.Source == Queries {
				out = append(out, strings.TrimSuffix(filepath.Base(h.Key.Name), ".sql"))
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}

	for _, tc := range []struct {
		prompt string
		want   []string
	}{
		{"w:finance past:1d", []string{"fresh"}},
		{"w:finance past:30d", []string{"fresh", "labeled", "stale"}},
		{"w:finance -between:30d-2d", []string{"fresh"}},
		{"l:team=data", []string{"labeled"}},
		{"w:finance -l:team", []string{"fresh", "stale"}},
	} {
		u := f.search(t, Request{Prompt: tc.prompt, Mode: All, Sources: Queries})
		if got := names(u); !slices.Equal(got, tc.want) {
			t.Errorf("%q queries = %v, want %v (%s)", tc.prompt, got, tc.want, u.Note)
		}
	}

	// w: reads the path inside the library, not the folders above it.
	root := strings.ToLower(filepath.Base(filepath.Dir(lib.Root)))
	if u := f.search(t, Request{Prompt: "w:" + root, Mode: All, Sources: Queries}); len(names(u)) != 0 {
		t.Errorf("w:%s matched the library's parent folder: %v", root, names(u))
	}

	// The open tab has unsaved edits: it changed now, whatever its file's
	// time. Its file was saved 3 days ago.
	open, _ := f.workspace.CurrentQuery()
	openName := strings.TrimSuffix(filepath.Base(open.Path), ".sql")
	old := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(open.Path, old, old); err != nil {
		t.Fatal(err)
	}
	f.workspace.Edited("SELECT 'unsaved edit'", 1, 1)
	if !f.workspace.Unsaved() {
		t.Fatal("the open tab has no unsaved edits")
	}
	if got := names(f.search(t, Request{Prompt: "past:1h", Mode: All, Sources: Queries})); !slices.Contains(got, openName) {
		t.Errorf("past:1h with unsaved edits = %v, want the open tab %s", got, openName)
	}
	if got := names(f.search(t, Request{Prompt: "between:30d-2d", Mode: All, Sources: Queries})); slices.Contains(got, openName) {
		t.Errorf("between:30d-2d kept the edited open tab: %v", got)
	}

	// The partial-label note shows only while l: is searched, and the open
	// tab's header is read once, not on every search.
	f.search(t, Request{Prompt: "l:team", Mode: All, Sources: Queries})
	read := f.session.library.labelBytes
	f.search(t, Request{Prompt: "l:team", Mode: All, Sources: Queries})
	if again := f.session.library.labelBytes; again != read {
		t.Errorf("a second l: search read %d more header bytes", again-read)
	}
	f.session.library.labelsCut = true
	if u := f.search(t, Request{Prompt: "l:team", Mode: All, Sources: Queries}); !strings.Contains(u.Note, "Query label coverage is partial") {
		t.Errorf("l: with a cut budget: note %q", u.Note)
	}
	if u := f.search(t, Request{Prompt: "fresh", Mode: All, Sources: Queries}); strings.Contains(u.Note, "label") {
		t.Errorf("a search without l: notes %q", u.Note)
	}

	// A snapshot's times are when it was taken.
	_, g := parseGrammar("past:1d")
	g.files = g.full
	g.now = windowNow
	if !g.keepFile(&fileRow{created: windowNow.Add(-time.Hour), modified: windowNow.Add(-time.Hour)}) ||
		g.keepFile(&fileRow{created: daysAgo(3), modified: daysAgo(3)}) {
		t.Error("snapshot rows misread the window")
	}
}

// liveLabels is a CatalogSearch that records each request's labels.
type liveLabels struct {
	mu     sync.Mutex
	labels [][]catalog.LabelFilter
}

func (l *liveLabels) Search(_ context.Context, req catalog.SearchRequest, _ func(catalog.SearchUpdate)) catalog.SearchUpdate {
	l.mu.Lock()
	l.labels = append(l.labels, req.Predicate.Labels)
	l.mu.Unlock()
	return catalog.SearchUpdate{Phase: catalog.SearchPhaseDone}
}

func (*liveLabels) Prefetch(catalog.IndexScope) {}

func TestTelescopeCatalogLabels(t *testing.T) {
	live := &liveLabels{}
	entries := []app.ExplorerEntry{
		{Info: app.ObjectInfo{Kind: app.KindDataset, Project: "p", Dataset: "orders_prod", Labels: map[string]string{"env": "prod"}}},
		{Info: app.ObjectInfo{Kind: app.KindDataset, Project: "p", Dataset: "orders_dev"}},
	}
	updates := make(chan Update, 64)
	s := New(Options{Explorer: app.ExplorerSnapshot{Objects: entries, CatalogSearch: live}}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	datasets := func(u Update) []string {
		var out []string
		for _, h := range u.Hits {
			if h.Key.Source == Catalog {
				out = append(out, h.Key.Dataset)
			}
		}
		slices.Sort(out)
		return out
	}

	if got := datasets(runSessionSearch(t, s, updates, Request{Prompt: "orders l:env=prod", Mode: All, Sources: Catalog})); !slices.Equal(got, []string{"orders_prod"}) {
		t.Errorf("l:env=prod datasets = %v", got)
	}

	if got := datasets(runSessionSearch(t, s, updates, Request{Prompt: "orders -l:env", Mode: All, Sources: Catalog})); !slices.Equal(got, []string{"orders_dev"}) {
		t.Errorf("-l:env datasets = %v", got)
	}

	live.mu.Lock()
	defer live.mu.Unlock()
	if len(live.labels) == 0 || !reflect.DeepEqual(live.labels[0], []catalog.LabelFilter{{Key: "env", Value: "prod"}}) {
		t.Errorf("live requests' labels = %+v", live.labels)
	}
}

func TestTelescopeGrammarNote(t *testing.T) {
	updates := make(chan Update, 64)
	s := New(Options{Loaded: grammarJobRows()}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	u := runSessionSearch(t, s, updates, Request{Prompt: "w:fin alpha", Mode: All, Sources: Jobs})
	if !strings.Contains(u.Note, "w: doesn't apply to jobs") || !slices.Equal(hitNames(u, Jobs), []string{"bquxjob_alpha1"}) {
		t.Errorf("jobs only: note %q, jobs %v", u.Note, hitNames(u, Jobs))
	}

	// The control: with every source checked, w: applies to queries.
	if u := runSessionSearch(t, s, updates, Request{Prompt: "w:fin alpha", Mode: All, Sources: AllSources}); strings.Contains(u.Note, "apply") {
		t.Errorf("all sources: note %q", u.Note)
	}
}

type userAndStateJobs struct {
	app.JobsBackend
	forbidAllUsers bool

	mu   sync.Mutex
	seen []bq.JobFilter
}

func (u *userAndStateJobs) ListJobs(_ context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	u.mu.Lock()
	u.seen = append(u.seen, f)
	u.mu.Unlock()

	if f.AllUsers && u.forbidAllUsers {
		return nil, &googleapi.Error{Code: 403, Message: "Access Denied: bigquery.jobs.listAll"}
	}

	page := &bq.JobPage{}
	if f.AllUsers {
		page.Jobs = append(page.Jobs, &bigquery.JobListJobs{
			JobReference: &bigquery.JobReference{ProjectId: f.Project, JobId: "coworker_job"},
			UserEmail:    "alice@example.com",
			State:        "RUNNING",
			Statistics:   &bigquery.JobStatistics{CreationTime: windowNow.Add(-time.Hour).UnixMilli()},
		})
	}
	page.Jobs = append(page.Jobs, &bigquery.JobListJobs{
		JobReference: &bigquery.JobReference{ProjectId: f.Project, JobId: "my_job"},
		UserEmail:    "me@example.com",
		State:        "DONE",
		Statistics:   &bigquery.JobStatistics{CreationTime: windowNow.Add(-time.Hour).UnixMilli()},
	})
	return page, nil
}

func (u *userAndStateJobs) filters() []bq.JobFilter {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.seen)
}

// TestTelescopeUserAndStatePushdown checks that u: elevates AllUsers to true
// (falling back to false on 403), state: forwards StateFilter and
// HistoryJobFields, and an impossible state skips jobs.list.
func TestTelescopeUserAndStatePushdown(t *testing.T) {
	api := &userAndStateJobs{}
	updates := make(chan Update, 64)
	s := New(Options{
		Jobs:   api,
		Filter: bq.JobFilter{Project: "synthetic", AllUsers: false},
		Now:    func() time.Time { return windowNow },
	}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	// Default open fetches AllUsers: false; typing u:alice elevates AllUsers: true.
	runSessionSearch(t, s, updates, Request{Prompt: "", Mode: All, Sources: Jobs})
	u := runSessionSearch(t, s, updates, Request{Prompt: "u:alice state:running", Mode: All, Sources: Jobs})
	if got := hitNames(u, Jobs); !slices.Equal(got, []string{"coworker_job"}) {
		t.Fatalf("u:alice state:running hits = %v, want [coworker_job] (note %q)", got, u.Note)
	}

	seen := api.filters()
	if len(seen) < 2 {
		t.Fatalf("expected 2 ListJobs calls, got %d", len(seen))
	}
	last := seen[len(seen)-1]
	if !last.AllUsers || !slices.Equal(last.States, []string{"running"}) || last.Fields != bq.HistoryJobFields {
		t.Errorf("last filter = %+v, want AllUsers=true States=[running] Fields=HistoryJobFields", last)
	}

	// Impossible state skips ListJobs.
	before := len(api.filters())
	u = runSessionSearch(t, s, updates, Request{Prompt: "state:running state:error", Mode: All, Sources: Jobs})
	if len(hitNames(u, Jobs)) != 0 || len(api.filters()) != before {
		t.Errorf("impossible state: hits=%v, calls=%d", hitNames(u, Jobs), len(api.filters())-before)
	}

	// 403 on elevated AllUsers falls back to AllUsers: false cleanly.
	forbidAPI := &userAndStateJobs{forbidAllUsers: true}
	updates2 := make(chan Update, 64)
	s2 := New(Options{
		Jobs:   forbidAPI,
		Filter: bq.JobFilter{Project: "synthetic", AllUsers: false},
		Now:    func() time.Time { return windowNow },
	}, func(u Update) { updates2 <- u })
	t.Cleanup(func() { s2.Close(); <-s2.Done() })

	u2 := runSessionSearch(t, s2, updates2, Request{Prompt: "u:me", Mode: All, Sources: Jobs})
	if got := hitNames(u2, Jobs); !slices.Equal(got, []string{"my_job"}) {
		t.Fatalf("403 fallback hits = %v, want [my_job] (note %q)", got, u2.Note)
	}
	f2 := forbidAPI.filters()
	if len(f2) != 2 || !f2[0].AllUsers || f2[1].AllUsers {
		t.Errorf("403 fallback filters = %+v, want [AllUsers:true, AllUsers:false]", f2)
	}
}
