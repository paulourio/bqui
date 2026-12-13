package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// UIState is a window's panes and tabs, restored on launch (see Layout,
// which adds the window frame and split sizes). The editor text lives in
// tabs and query files, preferences in settings.json.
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
	// ExpandedFolders lists the relative folder paths expanded in the Queries
	// tree (folders start collapsed except the open query's ancestors).
	ExpandedFolders []string `json:"expandedFolders,omitempty"`
	// CollapsedWorkbooks lists the workbooks folded in earlier builds.
	CollapsedWorkbooks []string `json:"collapsedWorkbooks,omitempty"`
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
	// LineageLayout is the lineage graph's direction, "left-to-right"
	// or "top-to-bottom" (lineageview.DirName); empty is top to bottom.
	LineageLayout string `json:"lineageLayout,omitempty"`
	// LineageNames is how much of a table's path the lineage graph
	// shows: "name", "dataset" or "full" (lineageview.NamesKey);
	// empty is the name alone.
	LineageNames string `json:"lineageNames,omitempty"`
	// PlanSteps is how plan steps show in the stage panel and Exec
	// Details: "vars" as the plan's $n variables; empty is with
	// readable names.
	PlanSteps string `json:"planSteps,omitempty"`
}

// ObjectKey names a BigQuery object by kind and path.
type ObjectKey struct {
	Kind    string `json:"kind"`
	Project string `json:"project"`
	Dataset string `json:"dataset,omitempty"`
	Name    string `json:"name,omitempty"`
}

// ResultsRef locates results to reopen: a finished job, or a previewed
// table (JobID empty). FileID is the query file a job ran from, when
// known, so its column styles come back with it.
type ResultsRef struct {
	Project  string `json:"project"`
	Location string `json:"location,omitempty"`
	JobID    string `json:"jobId,omitempty"`
	Dataset  string `json:"dataset,omitempty"`
	Table    string `json:"table,omitempty"`
	FileID   string `json:"fileId,omitempty"`
}

const (
	uiStateKey = "ui_state"
	launchKey  = "launch"
)

// SaveViewStates upserts editor view states (window and file ID → opaque
// state) in one transaction and keeps only the keep most recently updated
// rows.
func (d *DB) SaveViewStates(ctx context.Context, states map[ViewKey]string, keep int) error {
	if keep < 0 {
		return fmt.Errorf("store: view states: %w (keep %d)", ErrNegativeLimit, keep)
	}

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

	for k, st := range states {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO view_states (window_id, file_id, state, updated) VALUES (?, ?, ?, ?)
			ON CONFLICT(window_id, file_id) DO UPDATE SET state=excluded.state, updated=excluded.updated`,
			k.Window, k.File, st, now); err != nil {
			_ = tx.Rollback()

			return fmt.Errorf("store: view states: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM view_states WHERE rowid NOT IN (
			SELECT rowid FROM view_states ORDER BY updated DESC, window_id, file_id LIMIT ?)`, keep); err != nil {
		_ = tx.Rollback()

		return fmt.Errorf("store: view states: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: view states: %w", err)
	}

	return nil
}

// ViewState returns a window's saved editor view state of a file, or the
// newest state any window saved for it, or "" if none.
func (d *DB) ViewState(ctx context.Context, k ViewKey) (string, error) {
	var st string

	err := d.db.QueryRowContext(ctx, `
		SELECT state FROM view_states WHERE file_id = ?
		ORDER BY window_id = ? DESC, updated DESC LIMIT 1`, k.File, k.Window).Scan(&st)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: view state: %w", err)
	}

	return st, nil
}

// ResetUIState forgets the saved layout, every editor view state and the
// column styles of table previews. Both Reset Interface to Defaults and
// the --reset-state launch reset come here. A query's column styles and
// chart picks belong to the query (its sidecar, or a record not yet moved
// there): they are kept.
func (d *DB) ResetUIState(ctx context.Context) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: reset: %w", err)
	}

	for _, q := range []string{
		`DELETE FROM meta WHERE key = '` + uiStateKey + `'`,
		`DELETE FROM view_states`,
		`DELETE FROM column_styles WHERE key LIKE '` + columnStylesTablePrefix + `%'`,
	} {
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
