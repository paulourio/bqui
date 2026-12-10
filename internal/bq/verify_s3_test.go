package bq

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"
)

func TestRepro_ListJobsPre1970MinCreationUnderflowsUint64(t *testing.T) {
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

func TestRepro_ListDatasetsAndTablesNilReferencePanics(t *testing.T) {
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

func TestRepro_PolledDMLQueryDropsDmlStats(t *testing.T) {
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
