package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// UIState is the window layout restored on launch. The editor text lives
// in tabs and query files, preferences in settings.json, and the window
// frame and split sizes in AppKit's own autosave.
type UIState struct {
	// Sidebar is the sidebar section ("explorer" or "workbooks").
	Sidebar string `json:"sidebar,omitempty"`
	// BottomTab is the selected bottom-pane tab ("results", "history", …).
	BottomTab string `json:"bottomTab,omitempty"`
	// Inspected is the explorer object shown in the inspector.
	Inspected *ObjectKey `json:"inspected,omitempty"`
	// InspectorTab is the inspector tab the user picked ("schema",
	// "details" or "preview").
	InspectorTab string `json:"inspectorTab,omitempty"`
	// SchemaColumns is the inspector schema's column order, by column
	// ID ("name", "type", "attr", "description"); empty is the default.
	SchemaColumns []string `json:"schemaColumns,omitempty"`
	// Expanded lists the expanded explorer containers ("project",
	// "project.dataset"), parents first.
	Expanded []string `json:"explorerExpanded,omitempty"`
	// CollapsedWorkbooks lists the workbooks folded in the Workbooks tree
	// (they start expanded).
	CollapsedWorkbooks []string `json:"collapsedWorkbooks,omitempty"`
	// JobsCollapsed folds the Job History section.
	JobsCollapsed bool `json:"jobHistoryCollapsed,omitempty"`
	// CollapsedTableGroups lists the Workbooks table groups the user
	// folded ("destination", "reference"); the rest start expanded.
	CollapsedTableGroups []string `json:"collapsedTableGroups,omitempty"`
	// Results are the results shown at quit.
	Results *ResultsRef `json:"results,omitempty"`
	// Zoom levels in points over the theme's font size (0: Actual Size)
	// of the editor, the results (grid and JSON) and the table preview.
	EditorZoom  int `json:"editorZoom,omitempty"`
	ResultsZoom int `json:"resultsZoom,omitempty"`
	PreviewZoom int `json:"previewZoom,omitempty"`
}

// ObjectKey names a BigQuery object by kind and path.
type ObjectKey struct {
	Kind    string `json:"kind"`
	Project string `json:"project"`
	Dataset string `json:"dataset,omitempty"`
	Name    string `json:"name,omitempty"`
}

// ResultsRef locates results to reopen: a finished job, or a previewed
// table (JobID empty).
type ResultsRef struct {
	Project  string `json:"project"`
	Location string `json:"location,omitempty"`
	JobID    string `json:"jobId,omitempty"`
	Dataset  string `json:"dataset,omitempty"`
	Table    string `json:"table,omitempty"`
}

const (
	uiStateKey = "ui_state"
	launchKey  = "launch"
)

// LoadUIState reads the saved layout (zero if none was saved).
func (d *DB) LoadUIState(ctx context.Context) (UIState, error) {
	var s UIState

	v, err := d.Meta(ctx, uiStateKey)
	if err != nil || v == "" {
		return s, err
	}

	if err := json.Unmarshal([]byte(v), &s); err != nil {
		return UIState{}, fmt.Errorf("store: ui state: %w", err)
	}

	return s, nil
}

// SaveUIState stores the layout as encoded by EncodeUIState.
func (d *DB) SaveUIState(ctx context.Context, encoded []byte) error {
	return d.SetMeta(ctx, uiStateKey, string(encoded))
}

// EncodeUIState encodes the layout canonically, so equal layouts encode to
// equal bytes (callers skip writes that would change nothing).
func EncodeUIState(s UIState) ([]byte, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return nil, fmt.Errorf("store: ui state: %w", err)
	}

	return b, nil
}

// SaveViewStates upserts editor view states (file ID → opaque state) in one
// transaction and keeps only the keep most recently updated rows.
func (d *DB) SaveViewStates(ctx context.Context, states map[string]string, keep int) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: view states: %w", err)
	}

	// Pruning keeps the most recently updated states, so updated must
	// grow across saves even within one millisecond; with a tie, the
	// file_id order could prune the newest state instead.
	var last int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(updated), 0) FROM view_states`).Scan(&last); err != nil {
		_ = tx.Rollback()

		return fmt.Errorf("store: view states: %w", err)
	}

	now := max(time.Now().UnixMilli(), last+1)

	for id, st := range states {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO view_states (file_id, state, updated) VALUES (?, ?, ?)
			ON CONFLICT(file_id) DO UPDATE SET state=excluded.state, updated=excluded.updated`, id, st, now); err != nil {
			_ = tx.Rollback()

			return fmt.Errorf("store: view states: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM view_states WHERE file_id NOT IN (
			SELECT file_id FROM view_states ORDER BY updated DESC, file_id LIMIT ?)`, keep); err != nil {
		_ = tx.Rollback()

		return fmt.Errorf("store: view states: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: view states: %w", err)
	}

	return nil
}

// ViewState returns a file's saved editor view state ("" if none).
func (d *DB) ViewState(ctx context.Context, fileID string) (string, error) {
	var st string

	err := d.db.QueryRowContext(ctx, `SELECT state FROM view_states WHERE file_id = ?`, fileID).Scan(&st)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: view state: %w", err)
	}

	return st, nil
}

// ResetUIState forgets the saved layout and every editor view state.
func (d *DB) ResetUIState(ctx context.Context) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: reset: %w", err)
	}

	for _, q := range []string{`DELETE FROM meta WHERE key = '` + uiStateKey + `'`, `DELETE FROM view_states`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			_ = tx.Rollback()

			return fmt.Errorf("store: reset: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: reset: %w", err)
	}

	return nil
}

// Launch states recorded by MarkLaunch.
const (
	LaunchStarting = "starting" // set before restoring; still set after a crash
	LaunchStarted  = "started"  // the launch completed
)

// MarkLaunch records the launch state and returns the previous one.
func (d *DB) MarkLaunch(ctx context.Context, state string) (previous string, err error) {
	if previous, err = d.Meta(ctx, launchKey); err != nil {
		return "", err
	}

	return previous, d.SetMeta(ctx, launchKey, state)
}
