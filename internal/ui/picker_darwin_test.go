//go:build darwin

package ui

import (
	"context"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// The preview lane is held until the next main-thread turn. A finished read
// cannot repaint until then, even with a fast source.
func TestPickerSelectionClearsPreviousPreview(t *testing.T) {
	var text, key string
	onMain(t, func() {
		previous := picker.Hit{Key: picker.Key{Source: picker.Queries, Name: "alpha"}, Title: "alpha"}
		next := picker.Hit{Key: picker.Key{Source: picker.Queries, Name: "beta"}, Title: "beta"}
		w := pickerWindow{
			rows: []picker.Hit{previous, next}, selected: previous, index: 0,
			preview: appkit.NewTextView(), action: appkit.Button("Open", func() {}),
			ctx: t.Context(), previewQueue: make(chan pickerPreview, 1),
		}
		w.preview.SetSpans([]appkit.Span{{Text: "alpha\nSELECT 1 AS alpha"}})
		w.selectRow(1)
		defer w.stopPreview()
		text = objc.GoString(objc.Msg(w.preview.View, "string"))
		key = w.selected.Key.Name
	})
	if key != "beta" {
		t.Fatalf("next row selection = %q", key)
	}
	if text != "" {
		t.Errorf("selected %q, preview %q", key, text)
	}
}

type pickerJobPageFixture struct{ app.JobsBackend }

func (pickerJobPageFixture) ListJobs(_ context.Context, _ bq.JobFilter) (*bq.JobPage, error) {
	return &bq.JobPage{Jobs: []*bigquery.JobListJobs{{
		JobReference:  &bigquery.JobReference{ProjectId: "synthetic-project", Location: "US", JobId: "synthetic-no-sql"},
		Configuration: &bigquery.JobConfiguration{JobType: "QUERY"},
		State:         "DONE",
	}}}, nil
}

func TestPickerInspectsJobWithoutSQL(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 'unchanged'")
	ref := bq.JobRef{Project: "synthetic-project", Location: "US", JobID: "synthetic-no-sql"}
	path := s.Workspace.Tab().File
	onMain(t, func() {
		s.opts.Jobs = pickerJobPageFixture{s.opts.Jobs}
		s.History.Model.Reload(ref.Project, false)
		s.openPicker(picker.Names)
		w := s.searchWin
		w.request.Sources = picker.Jobs
		w.request.Prompt = ref.JobID
		w.search()
	})
	await := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var done bool
			onMain(t, func() { done = check() })
			if done {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("picker native condition timed out")
	}
	await(func() bool {
		w := s.searchWin
		return w != nil && w.index >= 0 && w.index < len(w.rows) && w.rows[w.index].Key.Job() == ref
	})
	onMain(t, func() { s.searchWin.activate() })
	await(func() bool {
		j := s.Inspector.job
		return s.searchWin == nil && j != nil && j.ref == ref
	})
	if _, draft := s.Workspace.Draft(); draft || s.Workspace.Tab().File != path {
		t.Fatal("SQL-less job activation replaced the open document")
	}
}
