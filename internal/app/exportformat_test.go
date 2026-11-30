package app

import (
	"testing"

	"github.com/paulourio/bqui/internal/store"
)

// TestStateExportFormat checks the last export pick survives a flush and
// a relaunch (safe mode included), that Reset clears it, and that an
// unknown ID reads as no pick.
func TestStateExportFormat(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	if got := s.ExportFormat(); got != "" {
		t.Fatalf("before any pick: %q", got)
	}

	s.SetExportFormat("ndjson")
	s.SetExportFormat("xlsx-but-unknown") // ignored

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	if got := mustOpenState(t, db, false).ExportFormat(); got != "ndjson" {
		t.Fatalf("after a relaunch: %q", got)
	}

	// A launch that did not finish: the next one restores in safe mode,
	// which keeps the pick.
	if _, err := db.MarkLaunch(t.Context(), store.LaunchStarting); err != nil {
		t.Fatal(err)
	}

	safe := mustOpenState(t, db, false)
	if safe.Mode() != RestoreSafe || safe.ExportFormat() != "ndjson" {
		t.Fatalf("safe mode %v: %q", safe.Mode(), safe.ExportFormat())
	}

	if err := safe.Reset(); err != nil {
		t.Fatal(err)
	}

	if got := safe.ExportFormat(); got != "" {
		t.Errorf("after Reset: %q", got)
	}

	if got := mustOpenState(t, db, false).ExportFormat(); got != "" {
		t.Errorf("Reset did not reach the database: %q", got)
	}
}

// TestLayoutExportFormatDecode checks an unknown saved ID reads as no
// pick and a version 1 layout decodes with none.
func TestLayoutExportFormatDecode(t *testing.T) {
	db := openStateDB(t)
	ctx := t.Context()

	if err := db.SetMeta(ctx, "ui_state", `{"version":2,"exportFormat":"bogus"}`); err != nil {
		t.Fatal(err)
	}

	if got := mustOpenState(t, db, false).ExportFormat(); got != "" {
		t.Errorf("unknown ID: %q", got)
	}

	l, v1, err := store.DecodeLayout([]byte(`{"sidebar":"workbooks"}`))
	if err != nil || !v1 || l.ExportFormat != "" {
		t.Errorf("version 1 layout: %+v, v1 %v, %v", l, v1, err)
	}

	if _, ok := ExportChoiceByID("csv"); !ok || ExportChoices[0].ID != "csv" {
		t.Error("CSV is not the first export choice")
	}
}
