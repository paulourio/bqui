//go:build live

package sqlmap

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
)

// captureMaxBytes bounds what one capture query may bill.
const captureMaxBytes = 20 << 20

// TestLiveCapture runs each corpus statement that reads only public
// tables in BQUI_LIVE_PROJECT, with the cache off, and rewrites its case
// with the real plan (source "captured"). Identifiers of the project and
// job are replaced by placeholders, and checked gone, before writing.
//
//	BQUI_LIVE_PROJECT=<project> go test -tags live ./internal/sqlmap -run TestLiveCapture -v -count=1
//
// Afterwards run TestCorpus with -update and review each case: a case
// captured from "pending" has no expectations yet, and TestCorpus lists
// its boxes as unreviewed.
func TestLiveCapture(t *testing.T) {
	project := os.Getenv("BQUI_LIVE_PROJECT")
	if project == "" {
		t.Skip("set BQUI_LIVE_PROJECT to run")
	}

	ctx := t.Context()

	svc, err := bigquery.NewService(ctx)
	if err != nil {
		t.Fatal(err)
	}

	files, err := filepath.Glob(filepath.Join("testdata", "corpus", "*.json"))
	if err != nil {
		t.Fatal(err)
	}

	for _, f := range files {
		c := loadCase(t, f)
		if !capturable(c) {
			continue
		}

		stages, err := runForPlan(t, svc, project, c.SQL)
		if err != nil {
			t.Logf("%s: not captured: %v", f, err)

			continue
		}

		c.Source, c.Note = "captured", "captured "+time.Now().UTC().Format("2006-01-02")
		c.Plan.QueryPlan = stages

		var buf bytes.Buffer

		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", " ")

		if err := enc.Encode(c); err != nil {
			t.Fatal(err)
		}

		data := scrub(buf.Bytes(), project)
		if leak := strings.Contains(string(data), project); leak {
			t.Fatalf("%s: the project ID survived scrubbing", f)
		}

		if err := os.WriteFile(f, data, 0o600); err != nil {
			t.Fatal(err)
		}

		t.Logf("%s: captured %d stages", f, len(stages))
	}
}

// capturable reports a case whose statement is a query over public
// tables only: no DDL or DML (they would write), no made-up tables.
func capturable(c corpusCase) bool {
	// BQUI_LIVE_RECAPTURE=1 also refreshes cases this test captured
	// before (their note says so); the recorded fixture stays.
	again := os.Getenv("BQUI_LIVE_RECAPTURE") == "1" && c.Source == "captured" && strings.HasPrefix(c.Note, "captured ")
	if c.Source != "pending" && c.Source != "synthetic" && !again {
		return false
	}

	d, err := Index(c.SQL)
	if err != nil || d.Target.Path != nil {
		return false
	}

	for _, s := range d.Sources {
		if s.Kind == SrcTable && (len(s.Path) < 3 || s.Path[0] != "bigquery-public-data") {
			return false
		}
	}

	return true
}

// runForPlan runs sql and returns its plan's stages, trimmed to what the
// corpus keeps: IDs, names, inputs, steps and record counts.
func runForPlan(t *testing.T, svc *bigquery.Service, project, sql string) ([]*bigquery.ExplainQueryStage, error) {
	t.Helper()

	ctx := t.Context()
	off := false
	job := &bigquery.Job{Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{
		Query: sql, UseLegacySql: &off, UseQueryCache: &off, MaximumBytesBilled: captureMaxBytes,
	}}}

	j, err := svc.Jobs.Insert(project, job).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(2 * time.Minute)

	for j.Status == nil || j.Status.State != "DONE" {
		if time.Now().After(deadline) {
			return nil, errors.New("timed out")
		}

		time.Sleep(time.Second)

		if j, err = svc.Jobs.Get(project, j.JobReference.JobId).Location(j.JobReference.Location).Context(ctx).Do(); err != nil {
			return nil, err
		}
	}

	if j.Status.ErrorResult != nil {
		return nil, errors.New(j.Status.ErrorResult.Message)
	}

	if j.Statistics == nil || j.Statistics.Query == nil || len(j.Statistics.Query.QueryPlan) == 0 {
		return nil, errors.New("no plan")
	}

	out := make([]*bigquery.ExplainQueryStage, 0, len(j.Statistics.Query.QueryPlan))
	for _, s := range j.Statistics.Query.QueryPlan {
		// Record counts let the graph check the edge counts it infers.
		out = append(out, &bigquery.ExplainQueryStage{
			Id: s.Id, Name: s.Name, InputStages: s.InputStages, Steps: s.Steps,
			RecordsRead: s.RecordsRead, RecordsWritten: s.RecordsWritten,
		})
	}

	return out, nil
}

var (
	scriptDataset = regexp.MustCompile(`_script[0-9a-f]+`)
	email         = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
)

// scrub replaces identifiers a plan can carry: the project's ID, script
// datasets and email addresses.
func scrub(data []byte, project string) []byte {
	s := strings.ReplaceAll(string(data), project, "project-x")
	s = scriptDataset.ReplaceAllString(s, "_script0")
	s = email.ReplaceAllString(s, "user@example.com")

	return []byte(s)
}
