//go:build darwin

package ui

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

type historyCostJobsStub struct {
	page *bq.JobPage
}

func (h historyCostJobsStub) ListJobs(context.Context, bq.JobFilter) (*bq.JobPage, error) {
	return h.page, nil
}

func (h historyCostJobsStub) GetJob(context.Context, bq.JobRef) (*bigquery.Job, error) {
	return &bigquery.Job{}, nil
}

func (h historyCostJobsStub) CancelJob(context.Context, bq.JobRef) error { return nil }

func TestHistoryCostAndBadges(t *testing.T) {
	now := time.Now().UnixMilli()
	jobs := []*bigquery.JobListJobs{
		{
			State:        "DONE",
			UserEmail:    "a@example.com",
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "j_select", Location: "US"},
			Configuration: &bigquery.JobConfiguration{
				JobType: "QUERY",
				Query:   &bigquery.JobConfigurationQuery{Query: "SELECT a FROM t"},
			},
			Statistics: &bigquery.JobStatistics{
				CreationTime: now, StartTime: now, EndTime: now + 1000,
				TotalSlotMs: 36_000_000, // 10 slot-h = $0.60 at $0.06/slot-h
				Query:       &bigquery.JobStatistics2{StatementType: "SELECT", TotalBytesProcessed: 6*(1<<20) + 130*(1<<10)},
			},
		},
		{
			State:        "DONE",
			UserEmail:    "a@example.com",
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "j_comment", Location: "US"},
			Configuration: &bigquery.JobConfiguration{
				JobType: "QUERY",
				Query:   &bigquery.JobConfigurationQuery{Query: "-- long header comment describing daily rollup for team\nSELECT 1"},
			},
			Statistics: &bigquery.JobStatistics{
				CreationTime: now - 1000, StartTime: now - 1000, EndTime: now,
				TotalSlotMs: 100, // <$0.01
				Query:       &bigquery.JobStatistics2{StatementType: "SELECT", TotalBytesProcessed: 512},
			},
		},
		{
			State:        "DONE",
			UserEmail:    "a@example.com",
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "j_script", Location: "US"},
			Configuration: &bigquery.JobConfiguration{
				JobType: "QUERY",
				Query:   &bigquery.JobConfigurationQuery{Query: "DECLARE x INT64 DEFAULT 1; SELECT x;"},
			},
			Statistics: &bigquery.JobStatistics{
				CreationTime: now - 2000, StartTime: now - 2000, EndTime: now,
				TotalSlotMs: 72_000_000, // 20 slot-h = $1.20 (includes child)
				Query:       &bigquery.JobStatistics2{StatementType: "SCRIPT", TotalBytesProcessed: 2 << 20},
			},
		},
		{
			State:        "DONE",
			UserEmail:    "a@example.com",
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "j_child", Location: "US"},
			Configuration: &bigquery.JobConfiguration{
				JobType: "QUERY",
				Query:   &bigquery.JobConfigurationQuery{Query: "CREATE OR REPLACE TABLE p.d.t AS SELECT 1"},
			},
			Statistics: &bigquery.JobStatistics{
				CreationTime: now - 2100, StartTime: now - 2100, EndTime: now - 1500,
				ParentJobId: "j_script",
				TotalSlotMs: 72_000_000, // should be skipped in unfiltered total
				Query:       &bigquery.JobStatistics2{StatementType: "CREATE_TABLE_AS_SELECT", TotalBytesProcessed: 2 << 20},
			},
		},
		{
			State:         "DONE",
			UserEmail:     "a@example.com",
			JobReference:  &bigquery.JobReference{ProjectId: "p", JobId: "j_load", Location: "US"},
			Configuration: &bigquery.JobConfiguration{JobType: "LOAD"},
			Statistics: &bigquery.JobStatistics{
				CreationTime: now - 3000, StartTime: now - 3000, EndTime: now - 2900,
				TotalSlotMs: 0,
			},
		},
	}

	tmp := t.TempDir()
	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	q, err := lib.CreateQuery(wb.Name, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	var s *Shell
	onMain(t, func() {
		var serr error
		s, serr = NewShell(Options{
			Deterministic: true,
			Backend:       &app.FakeBackend{},
			Queries:       &stubQueryBackend{schema: nestedTestBQSchema()},
			Jobs:          historyCostJobsStub{page: &bq.JobPage{Jobs: jobs}},
			Workspace:     ws,
			Settings:      &store.Settings{BillingProject: "p"},
			SpillDir:      t.TempDir(),
		})
		if serr != nil {
			t.Fatal(serr)
		}

		s.OpenLibraryQuery(q.Path)
		s.SelectTab(TabHistory)
		s.History.SetPricing(app.Pricing{PerSlotHour: 0.06, Symbol: "$"})
		s.History.SetScope(HistoryScopeMine)
	})
	defer onMain(t, func() {
		if s != nil {
			objc.Msg(s.Window, "close")
		}
	})

	waitMain(t, "history jobs loaded", func() bool {
		return len(s.History.Rows()) == len(jobs) && !s.History.Model.Loading()
	})

	onMain(t, func() {
		wantCols := []string{"state", "job", "created", "duration", "processed", "cost", "query", "user"}
		if got := s.History.Table.ColumnIDs(); !slices.Equal(got, wantCols) {
			t.Fatalf("columns = %v, want %v", got, wantCols)
		}

		if !s.History.CostShown() {
			t.Fatal("expected History Cost column visible")
		}

		// Check per-row processed (precision 0) and cost cells.
		if got := s.History.Table.VisibleText(0, "processed"); got.Text != "6 MiB" || got.ToolTip != "6.13 MiB" {
			t.Errorf("row 0 processed = %+v, want Text=%q ToolTip=%q", got, "6 MiB", "6.13 MiB")
		}
		if got := s.History.Table.VisibleText(1, "processed"); got.Text != "512 B" || got.ToolTip != "" {
			t.Errorf("row 1 processed = %+v, want Text=%q empty tooltip", got, "512 B")
		}
		if got := s.History.Table.VisibleText(0, "cost").Text; got != "$0.60" {
			t.Errorf("row 0 cost = %q, want %q", got, "$0.60")
		}
		if got := s.History.Table.VisibleText(1, "cost").Text; got != "<$0.01" {
			t.Errorf("row 1 cost = %q, want %q", got, "<$0.01")
		}
		if got := s.History.Table.VisibleText(4, "cost").Text; got != "" {
			t.Errorf("row 4 (0 slot-ms) cost = %q, want empty", got)
		}

		// Header total skips j_child (covered by j_script): 10 + 20 slot-h + 100ms = $1.80.
		_, _, count, _ := s.History.HeaderViews()
		if got := appkit.StringValue(count); got != "5 jobs · $1.80" {
			t.Errorf("header count = %q, want %q", got, "5 jobs · $1.80")
		}

		// Filtering to just the child job sums that child ($1.20).
		s.History.SetFilter("j:j_child")
		if got := appkit.StringValue(count); got != "1 jobs · $1.20" {
			t.Errorf("filtered child header count = %q, want %q", got, "1 jobs · $1.20")
		}
		s.History.SetFilter("")

		// Check inline badges in the Query column.
		objc.Msg(s.History.Table.View, "layoutSubtreeIfNeeded")
		if c := s.History.Table.VisibleText(0, "query"); c.Badge != "" {
			t.Errorf("row 0 plain SELECT badge = %q, want empty", c.Badge)
		}
		if c := s.History.Table.VisibleText(1, "query"); c.Badge != "SELECT" || c.BadgeFill == objc.Nil {
			t.Errorf("row 1 commented SELECT badge = %q fill=%v, want SELECT", c.Badge, c.BadgeFill)
		}
		if c := s.History.Table.VisibleText(2, "query"); c.Badge != "SCRIPT" {
			t.Errorf("row 2 SCRIPT badge = %q, want SCRIPT", c.Badge)
		}
		if c := s.History.Table.VisibleText(3, "query"); c.Badge != "CTAS" || !strings.HasPrefix(c.ToolTip, "CREATE_TABLE_AS_SELECT\n") {
			t.Errorf("row 3 CTAS badge = %q tip=%q", c.Badge, c.ToolTip)
		}
		if c := s.History.Table.VisibleText(4, "query"); c.Badge != "LOAD" || c.Text != "" {
			t.Errorf("row 4 LOAD badge = %q text=%q", c.Badge, c.Text)
		}

		// Verify rendered badge cell view for row 2 (SCRIPT) and non-badge cell for row 0.
		if shown, _, _ := s.History.Table.CellBadge(0, "query"); shown {
			t.Errorf("row 0 rendered as badge cell, want plain grid cell")
		}
		if shown, badge, text := s.History.Table.CellBadge(2, "query"); !shown || badge != "SCRIPT" || !strings.HasPrefix(text, "DECLARE") {
			t.Errorf("row 2 CellBadge = (%v, %q, %q), want (true, SCRIPT, DECLARE...)", shown, badge, text)
		}

		// Hiding pricing hides Cost column and drops cost from header.
		s.History.SetPricing(app.Pricing{PerSlotHour: 0, Symbol: "$"})
		if s.History.CostShown() || s.Runs.CostShown() {
			t.Errorf("Cost column still shown when price_per_slot_hour == 0")
		}
		if got := appkit.StringValue(count); got != "5 jobs" {
			t.Errorf("hidden pricing header count = %q, want %q", got, "5 jobs")
		}

		// Restore pricing with R$ symbol and test Runs scope.
		s.History.SetPricing(app.Pricing{PerSlotHour: 0.30, Symbol: "R$"})
		if !s.History.CostShown() || !s.Runs.CostShown() {
			t.Errorf("Cost column not restored after SetPricing")
		}

		fileID := s.Workspace.FileID()
		if fileID == "" {
			t.Fatal("open query has no file ID")
		}
		base := time.Now()
		if err := db.RecordRun(context.Background(), store.Run{
			Started: base.Add(-time.Minute), Project: "p", JobID: "r_old", State: "done",
			SQL: "SELECT 1", FileID: fileID, SlotMs: 0,
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.RecordRun(context.Background(), store.Run{
			Started: base, Project: "p", JobID: "r_new", State: "done",
			SQL: "SELECT 2", FileID: fileID, Bytes: 15*(1<<20) + 400*(1<<10), SlotMs: 36_000_000, // 10 slot-h * R$0.30 = R$3.00
		}); err != nil {
			t.Fatal(err)
		}

		s.History.SetScope(HistoryScopeRuns)
	})

	waitMain(t, "runs loaded", func() bool {
		return len(s.Runs.Runs()) == 2
	})

	onMain(t, func() {
		if got := s.Runs.Table.VisibleText(0, "processed"); got.Text != "15 MiB" || got.ToolTip != "15.39 MiB" {
			t.Errorf("new run processed = %+v, want Text=%q ToolTip=%q", got, "15 MiB", "15.39 MiB")
		}
		if got := s.Runs.Table.VisibleText(0, "cost").Text; got != "R$3.00" {
			t.Errorf("new run cost = %q, want %q", got, "R$3.00")
		}
		if got := s.Runs.Table.VisibleText(1, "cost").Text; got != "" {
			t.Errorf("legacy run (0 slot-ms) cost = %q, want empty", got)
		}

		_, _, count, _ := s.History.HeaderViews()
		if got := appkit.StringValue(count); got != "2 runs · R$3.00" {
			t.Errorf("runs header count = %q, want %q", got, "2 runs · R$3.00")
		}
	})
}
