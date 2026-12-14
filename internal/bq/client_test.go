package bq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// fakeBQ is a minimal BigQuery REST v2 server for tests.
type fakeBQ struct {
	t        *testing.T
	polls    atomic.Int32
	lastReq  atomic.Pointer[bigquery.QueryRequest]
	jobError string
	// dryBytes answers dry runs (jobComplete false, so a poll would show).
	dryBytes int64
	// pageQuery is the query string of the last job_page request.
	pageQuery atomic.Pointer[url.Values]
}

func (f *fakeBQ) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/bigquery/v2")

	switch {
	case r.Method == http.MethodPost && path == "/projects/p/queries":
		var req bigquery.QueryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			f.t.Errorf("decode query request: %v", err)
		}

		f.lastReq.Store(&req)

		if req.DryRun {
			writeJSON(w, bigquery.QueryResponse{TotalBytesProcessed: f.dryBytes, StatementType: "SELECT"})

			return
		}

		writeJSON(w, bigquery.QueryResponse{
			JobComplete:  false,
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "job_1", Location: "US"},
			QueryId:      "q1",
		})
	case r.Method == http.MethodGet && path == "/projects/p/queries/job_1":
		if r.URL.Query().Get("location") != "US" {
			f.t.Errorf("getQueryResults without location: %s", r.URL.RawQuery)
		}

		if r.URL.Query().Get("formatOptions.useInt64Timestamp") != "true" {
			f.t.Errorf("getQueryResults without int64 timestamps: %s", r.URL.RawQuery)
		}

		if f.polls.Add(1) < 2 {
			writeJSON(w, bigquery.GetQueryResultsResponse{JobComplete: false})

			return
		}

		writeJSON(w, bigquery.GetQueryResultsResponse{
			JobComplete: true,
			Schema:      &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "n", Type: "INTEGER"}}},
			Rows:        []*bigquery.TableRow{{F: []*bigquery.TableCell{{V: "7"}}}},
			TotalRows:   1,
		})
	case r.Method == http.MethodGet && path == "/projects/p/queries/job_page":
		q := r.URL.Query()
		f.pageQuery.Store(&q)

		if q.Get("formatOptions.useInt64Timestamp") != "true" {
			f.t.Errorf("getQueryResults without int64 timestamps: %s", r.URL.RawQuery)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(pageBody))
	case r.Method == http.MethodGet && path == "/projects/p/jobs/job_1":
		job := bigquery.Job{
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "job_1", Location: "US"},
			Status:       &bigquery.JobStatus{State: "DONE"},
			Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{
				DestinationTable: &bigquery.TableReference{ProjectId: "p", DatasetId: "_anon", TableId: "anon_1"},
			}},
			Statistics: &bigquery.JobStatistics{
				TotalSlotMs: 42,
				Query:       &bigquery.JobStatistics2{StatementType: "SELECT", TotalBytesBilled: 10485760},
			},
		}

		if f.jobError != "" {
			job.Status.ErrorResult = &bigquery.ErrorProto{Message: f.jobError}
		}

		writeJSON(w, job)
	case r.Method == http.MethodGet && path == "/projects/p/datasets":
		if r.URL.Query().Get("pageToken") == "" {
			writeJSON(w, bigquery.DatasetList{
				Datasets:      []*bigquery.DatasetListDatasets{{DatasetReference: &bigquery.DatasetReference{ProjectId: "p", DatasetId: "a"}, Location: "US"}},
				NextPageToken: "next",
			})

			return
		}

		writeJSON(w, bigquery.DatasetList{
			Datasets: []*bigquery.DatasetListDatasets{{DatasetReference: &bigquery.DatasetReference{ProjectId: "p", DatasetId: "b"}, Location: "EU"}},
		})
	case r.Method == http.MethodGet && path == "/projects/p/jobs":
		q := r.URL.Query()
		f.pageQuery.Store(&q)
		if q.Get("projection") != "full" {
			f.t.Errorf("jobs.list projection = %s", r.URL.RawQuery)
		}

		writeJSON(w, bigquery.JobList{Jobs: []*bigquery.JobListJobs{{Id: "p:US.job_1", State: "RUNNING"}}, NextPageToken: "tok"})
	default:
		http.Error(w, `{"error":{"code":404,"message":"not found: `+r.Method+" "+path+`"}}`, http.StatusNotFound)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func newTestClient(t *testing.T, f *fakeBQ) *Client {
	t.Helper()

	f.t = t
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)

	c, err := New(context.Background(), Options{
		Project: "p",
		TokenProvider: func(context.Context) (string, error) {
			return "test-token", nil
		},
		ClientOptions: []option.ClientOption{
			option.WithEndpoint(srv.URL + "/bigquery/v2/"),
			option.WithHTTPClient(srv.Client()),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func TestQueryPollsUntilCompleteAndAttachesJob(t *testing.T) {
	f := &fakeBQ{}
	c := newTestClient(t, f)

	var progress int

	res, err := c.Query(context.Background(), QueryRequest{
		SQL:            "SELECT 7 AS n",
		MaxBytesBilled: 1 << 30,
		SessionID:      "sess-1",
		OnProgress:     func(*bigquery.Job) { progress++ },
	})
	if err != nil {
		t.Fatal(err)
	}

	req := f.lastReq.Load()
	if req.UseLegacySql == nil || *req.UseLegacySql {
		t.Error("legacy SQL must be explicitly disabled")
	}

	if req.JobCreationMode != jobCreationRequired {
		t.Errorf("session queries must require a job, got %q", req.JobCreationMode)
	}

	if len(req.ConnectionProperties) != 1 || req.ConnectionProperties[0].Value != "sess-1" {
		t.Errorf("session id not sent: %+v", req.ConnectionProperties)
	}

	if req.RequestId == "" || req.MaximumBytesBilled != 1<<30 {
		t.Errorf("request id / max bytes: %+v", req)
	}

	if f.polls.Load() != 2 || progress != 1 {
		t.Errorf("polls = %d, progress = %d", f.polls.Load(), progress)
	}

	rows, err := DecodeRowsJSON(res.Schema.Fields, res.RawRows)
	if err != nil || len(rows) != 1 || rows[0][0] != int64(7) {
		t.Fatalf("rows = %v, %v", rows, err)
	}

	if res.Destination == nil || res.Destination.Table != "anon_1" || res.Statement != "SELECT" || res.SlotMs != 42 {
		t.Errorf("job details not attached: %+v", res)
	}
}

func TestQueryReportsJobError(t *testing.T) {
	c := newTestClient(t, &fakeBQ{jobError: "Syntax error at [1:8]"})

	_, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT"})
	if !errors.Is(err, ErrQueryFailed) || !strings.Contains(err.Error(), "Syntax error") {
		t.Fatalf("err = %v", err)
	}
}

// A dry run sends dryRun, returns the bytes it would process and never
// polls for results or reads a job.
func TestQueryDryRun(t *testing.T) {
	f := &fakeBQ{dryBytes: 1330409064765}
	c := newTestClient(t, f)

	res, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT * FROM `p.d.v` LIMIT 1024", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}

	if req := f.lastReq.Load(); !req.DryRun {
		t.Error("dryRun not sent")
	}

	if !res.DryRun || res.BytesProc != f.dryBytes || f.polls.Load() != 0 || res.Job != nil {
		t.Errorf("result %+v after %d polls", res, f.polls.Load())
	}
}

func TestQueryDefaultsToOptionalJobCreation(t *testing.T) {
	f := &fakeBQ{}
	c := newTestClient(t, f)

	if _, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}

	if got := f.lastReq.Load().JobCreationMode; got != jobCreationOptional {
		t.Errorf("JobCreationMode = %q", got)
	}
}

func TestListDatasetsFollowsPages(t *testing.T) {
	c := newTestClient(t, &fakeBQ{})

	ds, err := c.ListDatasets(context.Background(), "", false)
	if err != nil {
		t.Fatal(err)
	}

	if len(ds) != 2 || ds[0].Ref.Dataset != "a" || ds[1].Location != "EU" {
		t.Fatalf("datasets = %+v", ds)
	}
}

func TestListJobsFilter(t *testing.T) {
	f := &fakeBQ{}
	c := newTestClient(t, f)

	page, err := c.ListJobs(context.Background(), JobFilter{AllUsers: true, States: []string{"running"}})
	if err != nil {
		t.Fatal(err)
	}

	if q := *f.pageQuery.Load(); q.Get("allUsers") != "true" || q.Get("stateFilter") != "running" {
		t.Errorf("jobs.list query = %v", q)
	}

	if len(page.Jobs) != 1 || page.NextPageToken != "tok" {
		t.Fatalf("page = %+v", page)
	}

	minT := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	maxT := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	if _, err := c.ListJobs(context.Background(), JobFilter{
		MinCreation: minT,
		MaxCreation: maxT,
		Fields:      UsageJobFields,
	}); err != nil {
		t.Fatal(err)
	}

	q := *f.pageQuery.Load()
	if q.Get("fields") != UsageJobFields {
		t.Errorf("fields = %q, want %q", q.Get("fields"), UsageJobFields)
	}

	if q.Get("minCreationTime") == "" || q.Get("maxCreationTime") == "" {
		t.Errorf("creation time bounds missing: %v", q)
	}

	if _, err := c.ListJobs(context.Background(), JobFilter{Fields: HistoryJobFields}); err != nil {
		t.Fatal(err)
	}

	if got := f.pageQuery.Load().Get("fields"); got != HistoryJobFields {
		t.Errorf("history fields = %q, want %q", got, HistoryJobFields)
	}

	if !IsForbidden(fmt.Errorf("wrap: %w", &googleapi.Error{Code: http.StatusForbidden})) {
		t.Error("IsForbidden(403) = false")
	}

	if IsForbidden(fmt.Errorf("wrap: %w", &googleapi.Error{Code: http.StatusNotFound})) {
		t.Error("IsForbidden(404) = true")
	}
}

func TestNotFoundAndNoProject(t *testing.T) {
	c := newTestClient(t, &fakeBQ{})

	_, err := c.GetTable(context.Background(), TableRef{"p", "d", "missing"})
	if !IsNotFound(err) {
		t.Errorf("IsNotFound(%v) = false", err)
	}

	empty := &Client{svc: c.svc}
	if _, err := empty.ListDatasets(context.Background(), "", false); !errors.Is(err, ErrNoProject) {
		t.Errorf("err = %v, want ErrNoProject", err)
	}
}

func TestRequestIDIsUUIDv4(t *testing.T) {
	id := requestID()
	if len(id) != 36 || id[14] != '4' || !strings.ContainsRune("89ab", rune(id[19])) {
		t.Errorf("requestID = %q", id)
	}

	if id == requestID() {
		t.Error("request IDs must differ")
	}
}

// The provider (bqlang's ADC→gcloud chain) owns token lifetimes: ADC hands
// out a cached token until 10 s before it expires. A token must therefore
// be used as the provider returns it, never cached past that; a minute of
// reuse sent expired tokens for up to 50 s every hour (401 "Invalid
// Credentials" in a long live run).
func TestTokenSourceFollowsProviderRotation(t *testing.T) {
	current := atomic.Value{}
	current.Store("tok-1")

	ts := TokenSource(func(context.Context) (string, error) { return current.Load().(string), nil })

	if tok, err := ts.Token(); err != nil || tok.AccessToken != "tok-1" {
		t.Fatalf("first token = %v, %v", tok, err)
	}

	current.Store("tok-2") // the provider refreshed: tok-1 is about to expire

	if tok, err := ts.Token(); err != nil || tok.AccessToken != "tok-2" {
		t.Fatalf("token after rotation = %v, %v; want tok-2", tok, err)
	}
}

// The same through the REST client, whose transport keeps its own token
// cache keyed on the reported expiry: the header must follow rotation too.
func TestRequestsFollowProviderRotation(t *testing.T) {
	var seen atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get("Authorization"))
		http.Error(w, `{"error":{"code":404,"message":"nope"}}`, http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	current := atomic.Value{}
	current.Store("tok-1")

	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return current.Load().(string), nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint(srv.URL + "/bigquery/v2/")}, // production auth path
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"tok-1", "tok-2", "tok-3"} {
		current.Store(want)

		_, _ = c.GetTable(context.Background(), TableRef{"p", "d", "t"})
		if got := seen.Load(); got != "Bearer "+want {
			t.Fatalf("generated client Authorization = %v, want Bearer %s", got, want)
		}

		_, _ = c.ResultPageRaw(context.Background(), JobRef{Project: "p", JobID: "j"}, "", 0)
		if got := seen.Load(); got != "Bearer "+want {
			t.Fatalf("raw client Authorization = %v, want Bearer %s", got, want)
		}
	}
}

func TestListMetadataCap(t *testing.T) {
	old := maxListedObjects
	maxListedObjects = 5

	t.Cleanup(func() { maxListedObjects = old })

	var pageCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageCalls.Add(1)

		path := strings.TrimPrefix(r.URL.Path, "/bigquery/v2")
		switch path {
		case "/projects":
			writeJSON(w, bigquery.ProjectList{
				Projects: []*bigquery.ProjectListProjects{
					{Id: "p1"}, {Id: "p2"}, {Id: "p3"},
				},
				NextPageToken: "more",
			})
		case "/projects/p/datasets":
			writeJSON(w, bigquery.DatasetList{
				Datasets: []*bigquery.DatasetListDatasets{
					{DatasetReference: &bigquery.DatasetReference{ProjectId: "p", DatasetId: "d1"}},
					{DatasetReference: &bigquery.DatasetReference{ProjectId: "p", DatasetId: "d2"}},
					{DatasetReference: &bigquery.DatasetReference{ProjectId: "p", DatasetId: "d3"}},
				},
				NextPageToken: "more",
			})
		case "/projects/p/datasets/d/tables":
			writeJSON(w, bigquery.TableList{
				Tables: []*bigquery.TableListTables{
					{TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "t1"}},
					{TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "t2"}},
					{TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "t3"}},
				},
				NextPageToken: "more",
			})
		case "/projects/p/datasets/d/routines":
			writeJSON(w, bigquery.ListRoutinesResponse{
				Routines: []*bigquery.Routine{
					{RoutineReference: &bigquery.RoutineReference{ProjectId: "p", DatasetId: "d", RoutineId: "r1"}},
					{RoutineReference: &bigquery.RoutineReference{ProjectId: "p", DatasetId: "d", RoutineId: "r2"}},
					{RoutineReference: &bigquery.RoutineReference{ProjectId: "p", DatasetId: "d", RoutineId: "r3"}},
				},
				NextPageToken: "more",
			})
		case "/projects/p/datasets/d/models":
			writeJSON(w, bigquery.ListModelsResponse{
				Models: []*bigquery.Model{
					{ModelReference: &bigquery.ModelReference{ProjectId: "p", DatasetId: "d", ModelId: "m1"}},
					{ModelReference: &bigquery.ModelReference{ProjectId: "p", DatasetId: "d", ModelId: "m2"}},
					{ModelReference: &bigquery.ModelReference{ProjectId: "p", DatasetId: "d", ModelId: "m3"}},
				},
				NextPageToken: "more",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint(srv.URL + "/bigquery/v2/"), option.WithHTTPClient(srv.Client())},
	})
	if err != nil {
		t.Fatal(err)
	}

	ds := DatasetRef{Project: "p", Dataset: "d"}

	pageCalls.Store(0)

	if got, err := c.ListProjects(t.Context()); err != nil || len(got) != 5 || pageCalls.Load() != 2 {
		t.Fatalf("ListProjects: len=%d calls=%d err=%v", len(got), pageCalls.Load(), err)
	}

	pageCalls.Store(0)

	if got, err := c.ListDatasets(t.Context(), "p", false); err != nil || len(got) != 5 || pageCalls.Load() != 2 {
		t.Fatalf("ListDatasets: len=%d calls=%d err=%v", len(got), pageCalls.Load(), err)
	}

	pageCalls.Store(0)

	if got, err := c.ListTables(t.Context(), ds); err != nil || len(got) != 5 || pageCalls.Load() != 2 {
		t.Fatalf("ListTables: len=%d calls=%d err=%v", len(got), pageCalls.Load(), err)
	}

	pageCalls.Store(0)

	if got, err := c.ListRoutines(t.Context(), ds); err != nil || len(got) != 5 || pageCalls.Load() != 2 {
		t.Fatalf("ListRoutines: len=%d calls=%d err=%v", len(got), pageCalls.Load(), err)
	}

	pageCalls.Store(0)

	if got, err := c.ListModels(t.Context(), ds); err != nil || len(got) != 5 || pageCalls.Load() != 2 {
		t.Fatalf("ListModels: len=%d calls=%d err=%v", len(got), pageCalls.Load(), err)
	}
}

// A malformed list reply's null routines and models are dropped, and the
// cap counts only the entries kept.
func TestListRoutinesModelsSkipNull(t *testing.T) {
	old := maxListedObjects
	maxListedObjects = 2

	t.Cleanup(func() { maxListedObjects = old })

	var pageCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")

		switch strings.TrimPrefix(r.URL.Path, "/bigquery/v2") {
		case "/projects/p/datasets/d/routines":
			_, _ = w.Write([]byte(`{"routines":[null,{"routineReference":{"projectId":"p","datasetId":"d","routineId":"r1"}}],"nextPageToken":"more"}`))
		case "/projects/p/datasets/d/models":
			_, _ = w.Write([]byte(`{"models":[null,{"modelReference":{"projectId":"p","datasetId":"d","modelId":"m1"}}],"nextPageToken":"more"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint(srv.URL + "/bigquery/v2/"), option.WithHTTPClient(srv.Client())},
	})
	if err != nil {
		t.Fatal(err)
	}

	ds := DatasetRef{Project: "p", Dataset: "d"}

	pageCalls.Store(0)

	routines, err := c.ListRoutines(t.Context(), ds)
	if err != nil || len(routines) != 2 || pageCalls.Load() != 2 {
		t.Fatalf("ListRoutines: len=%d calls=%d err=%v", len(routines), pageCalls.Load(), err)
	}

	for i, r := range routines {
		if r == nil {
			t.Fatalf("ListRoutines[%d] is nil", i)
		}
	}

	pageCalls.Store(0)

	models, err := c.ListModels(t.Context(), ds)
	if err != nil || len(models) != 2 || pageCalls.Load() != 2 {
		t.Fatalf("ListModels: len=%d calls=%d err=%v", len(models), pageCalls.Load(), err)
	}

	for i, m := range models {
		if m == nil {
			t.Fatalf("ListModels[%d] is nil", i)
		}
	}
}

func TestWaitForResultsMinPollFloor(t *testing.T) {
	var polls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/bigquery/v2")
		switch {
		case r.Method == http.MethodPost && path == "/projects/p/queries":
			writeJSON(w, bigquery.QueryResponse{
				JobComplete:  false,
				JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "job_fast", Location: "US"},
			})
		case r.Method == http.MethodGet && path == "/projects/p/queries/job_fast":
			if polls.Add(1) < 3 {
				writeJSON(w, bigquery.GetQueryResultsResponse{JobComplete: false})

				return
			}

			writeJSON(w, bigquery.GetQueryResultsResponse{JobComplete: true})
		case r.Method == http.MethodGet && path == "/projects/p/jobs/job_fast":
			writeJSON(w, bigquery.Job{
				JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "job_fast", Location: "US"},
				Status:       &bigquery.JobStatus{State: "DONE"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint(srv.URL + "/bigquery/v2/"), option.WithHTTPClient(srv.Client())},
	})
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()

	if _, err := c.Query(t.Context(), QueryRequest{SQL: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}

	if elapsed := time.Since(start); elapsed < 2*minPollInterval-20*time.Millisecond {
		t.Fatalf("fast incomplete polls finished in %v, want >= %v", elapsed, 2*minPollInterval)
	}
}

// TestListJobsBeforeEpochBounds: a creation-time window that starts
// before 1970 sends valid jobs.list bounds instead of underflowing.
func TestListJobsBeforeEpochBounds(t *testing.T) {
	var gotMinCreation, gotMaxCreation string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMinCreation = r.URL.Query().Get("minCreationTime")
		gotMaxCreation = r.URL.Query().Get("maxCreationTime")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[]}`))
	}))
	defer srv.Close()

	c, err := New(context.Background(), Options{
		Project: "test-proj",
		TokenProvider: func(context.Context) (string, error) {
			return "fake-token", nil
		},
		ClientOptions: []option.ClientOption{
			option.WithEndpoint(srv.URL + "/"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// e.g. user types `past:30000d` (~82 years ago, 1944, well within time.Duration).
	pre1970 := time.Date(1944, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := c.ListJobs(context.Background(), JobFilter{MinCreation: pre1970, MaxCreation: pre1970}); err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	t.Logf("ListJobs with MinCreation=%v sent minCreationTime=%s maxCreationTime=%s", pre1970, gotMinCreation, gotMaxCreation)
	if gotMinCreation != "0" || gotMaxCreation != "0" {
		t.Errorf("pre-1970 MinCreation/MaxCreation (%v) underflowed or sent wrong bounds: min=%q max=%q",
			pre1970, gotMinCreation, gotMaxCreation)
	}
}

// TestListSkipsNullReferences: list replies with null entries or null
// references, and rows with null cells, are skipped or refused, never
// dereferenced.
func TestListSkipsNullReferences(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/projects":
			_, _ = w.Write([]byte(`{"projects":[null,{"id":"p1"}]}`))
		case "/projects/test-proj/datasets":
			_, _ = w.Write([]byte(`{"datasets":[null,{"friendlyName":"orphan"},{"datasetReference":{"projectId":"test-proj","datasetId":"ds1"}}]}`))
		case "/projects/test-proj/datasets/ds1/tables":
			_, _ = w.Write([]byte(`{"tables":[null,{"type":"TABLE"},{"tableReference":{"projectId":"test-proj","datasetId":"ds1","tableId":"t1"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(context.Background(), Options{
		Project: "test-proj",
		TokenProvider: func(context.Context) (string, error) {
			return "fake-token", nil
		},
		ClientOptions: []option.ClientOption{
			option.WithEndpoint(srv.URL + "/"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	projects, err := c.ListProjects(context.Background())
	if err != nil || len(projects) != 1 || projects[0].ID != "p1" {
		t.Fatalf("ListProjects = (%+v, %v), want 1 project p1", projects, err)
	}

	datasets, err := c.ListDatasets(context.Background(), "test-proj", false)
	if err != nil || len(datasets) != 1 || datasets[0].Ref.Dataset != "ds1" {
		t.Fatalf("ListDatasets = (%+v, %v), want 1 dataset ds1", datasets, err)
	}

	tables, err := c.ListTables(context.Background(), DatasetRef{Project: "test-proj", Dataset: "ds1"})
	if err != nil || len(tables) != 1 || tables[0].Ref.Table != "t1" {
		t.Fatalf("ListTables = (%+v, %v), want 1 table t1", tables, err)
	}

	fields := []*bigquery.TableFieldSchema{{Name: "a", Type: "STRING"}}
	if _, err := DecodeRows(fields, []*bigquery.TableRow{nil}); !errors.Is(err, ErrBadRow) {
		t.Fatalf("DecodeRows(nil row) err = %v, want ErrBadRow", err)
	}
	if _, err := DecodeRows(fields, []*bigquery.TableRow{{F: []*bigquery.TableCell{nil}}}); !errors.Is(err, ErrBadRow) {
		t.Fatalf("DecodeRows(nil cell) err = %v, want ErrBadRow", err)
	}
}

// TestPolledDMLKeepsDmlStats: a DML query whose result is polled keeps
// the job's DML statistics in QueryResult.DML.
func TestPolledDMLKeepsDmlStats(t *testing.T) {
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/projects/test-proj/queries":
			_, _ = w.Write([]byte(`{"jobComplete":false,"jobReference":{"projectId":"test-proj","jobId":"j1","location":"US"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/projects/test-proj/queries/j1":
			polls++
			_, _ = w.Write([]byte(`{"jobComplete":true,"numDmlAffectedRows":"42"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/projects/test-proj/jobs/j1":
			_, _ = w.Write([]byte(`{
				"jobReference":{"projectId":"test-proj","jobId":"j1","location":"US"},
				"status":{"state":"DONE"},
				"statistics":{
					"totalSlotMs":"120",
					"query":{
						"statementType":"INSERT",
						"totalBytesBilled":"10485760",
						"numDmlAffectedRows":"42",
						"dmlStats":{"insertedRowCount":"42"}
					}
				}
			}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	c, err := New(context.Background(), Options{
		Project: "test-proj",
		TokenProvider: func(context.Context) (string, error) {
			return "fake-token", nil
		},
		ClientOptions: []option.ClientOption{
			option.WithEndpoint(srv.URL + "/"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := c.Query(context.Background(), QueryRequest{SQL: "INSERT INTO t VALUES (1)"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if res.DML == nil || res.DML.InsertedRowCount != 42 || res.DMLAffected != 42 {
		t.Errorf("polled DML QueryResult.DML = %+v (DMLAffected=%d), want InsertedRowCount=42 (present in JobDetails.Statistics.Query.DmlStats=%+v)",
			res.DML, res.DMLAffected, res.JobDetails.Statistics.Query.DmlStats)
	}
}
