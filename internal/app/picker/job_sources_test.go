package picker

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"
	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

type pickerJobPage struct {
	app.JobsBackend
	page bq.JobPage
}

func (p pickerJobPage) ListJobs(context.Context, bq.JobFilter) (*bq.JobPage, error) {
	return &p.page, nil
}

func TestJobSourcesUseMatchedSQL(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db})
	if err != nil {
		t.Fatal(err)
	}
	ref := bq.JobRef{Project: "synthetic", Location: "synthetic", JobID: "query"}
	full := strings.Repeat("x", store.MaxRunTextBytes-5) + "tokenSuffix"
	local := "SELECT 42"
	listed := bq.JobRef{Project: ref.Project, Location: ref.Location, JobID: "listed-without-sql"}
	stored := "SELECT 17"
	for _, r := range []store.Run{
		{JobID: ref.JobID, Location: ref.Location, Project: ref.Project, SQL: full},
		{SQL: local, Error: "synthetic validation failure"},
		{JobID: listed.JobID, Location: listed.Location, Project: listed.Project, SQL: stored},
	} {
		if err := db.RecordRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	api := pickerJobPage{page: bq.JobPage{NextPageToken: "next", Jobs: []*bigquery.JobListJobs{{
		JobReference:  &bigquery.JobReference{ProjectId: ref.Project, Location: ref.Location, JobId: ref.JobID},
		Configuration: &bigquery.JobConfiguration{JobType: "QUERY", Query: &bigquery.JobConfigurationQuery{Query: full}},
	}}}}
	updates := make(chan Update, 32)
	s := New(Options{Workspace: ws, Filter: bq.JobFilter{Project: ref.Project}, Jobs: api, Loaded: []app.JobRow{{SQL: "unidentified"}, {Ref: listed, User: "synthetic-list-user"}}}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })
	search := func(q Request) Update {
		t.Helper()
		g := s.Search(q)
		timeout := time.After(5 * time.Second)
		for {
			select {
			case u := <-updates:
				if u.Generation == g && u.Done {
					return u
				}
			case <-timeout:
				t.Fatal("job search timed out")
			}
		}
	}
	cut := search(Request{Mode: SQL, Sources: Jobs, Regex: true, Prompt: "token$"})
	if len(cut.Hits) != 0 || !strings.Contains(cut.Note, "Remote History coverage is partial") {
		t.Fatal(cut)
	}
	for _, tc := range []struct {
		request Request
		text    string
	}{
		{Request{Mode: SQL, Sources: Jobs, Prompt: "tokenSuffix"}, full},
		{Request{Mode: Metadata, Sources: Jobs, Prompt: "validation failure"}, local},
		{Request{Mode: Metadata, Sources: Jobs, Prompt: "synthetic-list-user"}, stored},
	} {
		u := search(tc.request)
		if len(u.Hits) != 1 {
			t.Fatalf("prompt %q got %d hits", tc.request.Prompt, len(u.Hits))
		}
		text, err := s.Text(t.Context(), u.Hits[0])
		if err != nil || text != tc.text {
			t.Fatalf("prompt %q opened %d SQL bytes, expected %d (%v)", tc.request.Prompt, len(text), len(tc.text), err)
		}
	}
}

func TestMatchingUsesEditorLinesAndUnicodeNames(t *testing.T) {
	for _, prompt := range []string{"ς", "ςection"} {
		m, err := compile(Request{Mode: Names, Prompt: prompt})
		if err != nil || m.nameScore("Σection") == 0 {
			t.Fatalf("name %q did not match: %v", prompt, err)
		}
	}
	m, err := compile(Request{Mode: SQL, Regex: true, Prompt: "marker$"})
	if err != nil {
		t.Fatal(err)
	}
	h, found := m.contentMatch(t.Context(), "first\r\n🦉marker\r\n", Hit{Field: SQLField})
	if !found || h.Line != 2 || h.Column != 3 || h.Start != 4 || h.End != 10 || h.Excerpt != "🦉marker" {
		t.Fatalf("CRLF match %+v, found %t", h, found)
	}
	if _, ok := m.contentMatch(t.Context(), "marker\r", Hit{}); ok {
		t.Fatal("treated a standalone carriage return as CRLF")
	}
	for _, tc := range []struct {
		prompt string
		match  bool
	}{{"marker$", false}, {"marker", true}, {"marker\\b", false}} {
		rx, compileErr := compile(Request{Mode: SQL, Regex: true, Prompt: tc.prompt})
		if compileErr != nil {
			t.Fatal(compileErr)
		}
		if _, ok := rx.matchLines(t.Context(), "marker", Hit{}, true); ok != tc.match {
			t.Errorf("regex %q at unknown suffix matched %t", tc.prompt, ok)
		}
	}
	cr, err := compile(Request{Mode: SQL, Prompt: "\r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cr.matchLines(t.Context(), "marker\r", Hit{}, true); ok {
		t.Fatal("matched a carriage return that may be half of CRLF")
	}
}

func TestMetadataContinuationKeepsOwner(t *testing.T) {
	table := &catalog.TableMeta{Schema: []catalog.ColumnMeta{{Name: "nested", Fields: []catalog.ColumnMeta{{Name: "leaf", Description: "A heading\nsecond  line\nthird"}}}}}
	projection, ok := projectTable(table, 4096)
	if !ok {
		t.Fatal("projection exceeded limit")
	}
	if _, fits := projectTable(table, len(projection.fields)-1); fits {
		t.Fatal("continuation prefix did not count towards projection limit")
	}
	m, err := compile(Request{Mode: Metadata, Prompt: "second  line"})
	if err != nil {
		t.Fatal(err)
	}
	h, ok := m.contentMatch(t.Context(), projection.fields, Hit{Field: MetadataField, Key: Key{Source: Catalog}})
	if !ok || h.MetadataPath != "nested.leaf" {
		t.Fatalf("continuation owner %q, matched %t", h.MetadataPath, ok)
	}
}
