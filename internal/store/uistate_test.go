package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestUIStateRoundTripAndReset(t *testing.T) {
	ctx := context.Background()
	db, path := openTest(t)

	if got, err := db.LoadUIState(ctx); err != nil || got.Sidebar != "" || got.Results != nil {
		t.Fatalf("fresh ui state = %+v, %v", got, err)
	}

	want := UIState{
		Sidebar: "workbooks", BottomTab: "json", InspectorTab: "preview",
		SchemaColumns: []string{"type", "name", "attr", "description"},
		Inspected:     &ObjectKey{Kind: "table", Project: "p", Dataset: "d", Name: "t"},
		Expanded:      []string{"p", "p.d"}, CollapsedWorkbooks: []string{"old"},
		CollapsedTableGroups: []string{"reference"},
		Results:              &ResultsRef{Project: "p", Location: "US", JobID: "job_1"},
		EditorZoom:           2, ResultsZoom: -3, PreviewZoom: 5,
	}

	enc, err := EncodeUIState(want)
	if err != nil {
		t.Fatal(err)
	}

	if again, _ := EncodeUIState(want); string(again) != string(enc) {
		t.Fatal("encoding is not canonical")
	}

	if err = db.SaveUIState(ctx, enc); err != nil {
		t.Fatal(err)
	}

	if err = db.SaveViewStates(ctx, map[string]string{"f1": `{"a":1}`}, 10); err != nil {
		t.Fatal(err)
	}

	_ = db.Close()

	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	got, err := db2.LoadUIState(ctx)
	if err != nil || fmt.Sprint(got.Expanded) != "[p p.d]" || got.Results.JobID != "job_1" || got.Inspected.Name != "t" ||
		fmt.Sprint(got.CollapsedTableGroups) != "[reference]" ||
		fmt.Sprint(got.SchemaColumns) != "[type name attr description]" ||
		got.EditorZoom != 2 || got.ResultsZoom != -3 || got.PreviewZoom != 5 {
		t.Fatalf("restored = %+v, %v", got, err)
	}

	if v, _ := db2.ViewState(ctx, "f1"); v != `{"a":1}` {
		t.Fatalf("view state = %q", v)
	}

	if err := db2.ResetUIState(ctx); err != nil {
		t.Fatal(err)
	}

	if got, _ := db2.LoadUIState(ctx); got.Sidebar != "" {
		t.Errorf("after reset = %+v", got)
	}

	if v, _ := db2.ViewState(ctx, "f1"); v != "" {
		t.Errorf("view state after reset = %q", v)
	}
}

// TestUIStateDropsJobHistoryFold loads a row saved while the Workbooks
// tree had a Job History section: it decodes, and its key is gone once
// the state is encoded again.
func TestUIStateDropsJobHistoryFold(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	old := []byte(`{"sidebar":"workbooks","collapsedWorkbooks":["w"],"jobHistoryCollapsed":true}`)
	if err := db.SaveUIState(ctx, old); err != nil {
		t.Fatal(err)
	}

	got, err := db.LoadUIState(ctx)
	if err != nil || got.Sidebar != "workbooks" || fmt.Sprint(got.CollapsedWorkbooks) != "[w]" {
		t.Fatalf("old row = %+v, %v", got, err)
	}

	enc, err := EncodeUIState(got)
	if err != nil || strings.Contains(string(enc), "jobHistory") || !strings.Contains(string(enc), `"collapsedWorkbooks"`) {
		t.Fatalf("re-encoded = %s, %v", enc, err)
	}
}

func TestViewStatesKeepTheNewest(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	for i := range 5 {
		if err := db.SaveViewStates(ctx, map[string]string{fmt.Sprint("f", i): "s"}, 3); err != nil {
			t.Fatal(err)
		}
	}

	var n int
	if err := db.db.QueryRowContext(ctx, `SELECT count(*) FROM view_states`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("rows = %d, %v", n, err)
	}

	if v, _ := db.ViewState(ctx, "f4"); v != "s" {
		t.Error("the newest state was pruned")
	}
}

func TestMarkLaunchAndSaveCursor(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	if prev, err := db.MarkLaunch(ctx, LaunchStarting); err != nil || prev != "" {
		t.Fatalf("first launch prev = %q, %v", prev, err)
	}

	if prev, _ := db.MarkLaunch(ctx, LaunchStarted); prev != LaunchStarting {
		t.Fatalf("prev = %q", prev)
	}

	if found, err := db.SaveCursor(ctx, "main", 1, 2); err != nil || found {
		t.Fatalf("cursor on a missing tab = %v, %v", found, err)
	}

	if err := db.SaveTab(ctx, Tab{ID: "main", Title: "T", SQL: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}

	if found, err := db.SaveCursor(ctx, "main", 4, 5); err != nil || !found {
		t.Fatalf("cursor = %v, %v", found, err)
	}

	tabs, _ := db.Tabs(ctx)
	if len(tabs) != 1 || tabs[0].CursorLine != 4 || tabs[0].CursorCol != 5 || tabs[0].SQL != "SELECT 1" {
		t.Fatalf("tabs = %+v", tabs)
	}
}
