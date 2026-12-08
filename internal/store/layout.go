package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

const (
	// LayoutVersion is the version of the saved layout format: one entry
	// per window with its frame and split positions.
	LayoutVersion = 2
	// MaxLayoutWindows bounds the windows a saved layout keeps.
	MaxLayoutWindows = 8
	// MaxPickerSources bounds the Telescope source-override map decoded
	// from a saved layout.
	MaxPickerSources = 16
	// FirstWindow is the ID of the window a version 1 layout becomes. It
	// equals the editor tab ID of the single-window workspace.
	FirstWindow = "main"
)

// Layout is the saved state of every window, restored at launch: the
// meta row ui_state. Version 1 was a bare UIState, before the window
// frame and split positions moved here from AppKit's autosave.
type Layout struct {
	Version int `json:"version"`
	// Key is the ID of the key window at quit.
	Key string `json:"key,omitempty"`
	// Windows are in front-to-back order at quit.
	Windows []WindowLayout `json:"windows,omitempty"`
	// ExportFormat is the ID of the export format picked last from an
	// Export Results menu (app.ExportChoices), shared by every window;
	// "" before any pick.
	ExportFormat string `json:"exportFormat,omitempty"`
	// Statement is the legacy shared Exec Graph statement pane, kept for
	// fallback when a window has no Statement of its own; nil before the
	// user resizes or folds it.
	Statement *StatementPane `json:"statement,omitempty"`
	// PickerSources records Telescope source checkboxes whose state differs
	// from the default (for example "snapshots": true or "jobs": false);
	// omitted when every source is at its default. Shared by every window.
	PickerSources map[string]bool `json:"pickerSources,omitempty"`
}

// StatementPane is the statement pane's width beside the execution graph
// and whether it is folded away.
type StatementPane struct {
	Width  float64 `json:"width,omitempty"`
	Folded bool    `json:"folded,omitempty"`
}

// WindowLayout is one window's saved state.
type WindowLayout struct {
	ID string `json:"id"`
	// Tab names the window's row in the tabs table.
	Tab string `json:"tab"`
	// Library is the folder of the window's library ("": the default).
	Library string `json:"library,omitempty"`
	// Frame is NSWindow's saved-frame string ("x y w h sx sy sw sh": the
	// window, then the screen it was on).
	Frame     string         `json:"frame,omitempty"`
	Splits    *Splits        `json:"splits,omitempty"`
	Statement *StatementPane `json:"statement,omitempty"`
	UI        UIState        `json:"ui"`
}

// Splits are a window's divider positions, in points.
type Splits struct {
	// Sidebar and Inspector are the panes' widths; Editor is the
	// editor's height above the results.
	Sidebar            float64 `json:"sidebar,omitempty"`
	Inspector          float64 `json:"inspector,omitempty"`
	Editor             float64 `json:"editor,omitempty"`
	SidebarCollapsed   bool    `json:"sidebarCollapsed,omitempty"`
	InspectorCollapsed bool    `json:"inspectorCollapsed,omitempty"`
	// ContentCollapsed: the editor and results were collapsed to give the
	// inspector the window's width.
	ContentCollapsed bool `json:"contentCollapsed,omitempty"`
}

// Window returns the entry for id, if the layout has one.
func (l Layout) Window(id string) (WindowLayout, bool) {
	for _, w := range l.Windows {
		if w.ID == id {
			return w, true
		}
	}

	return WindowLayout{}, false
}

// DecodeLayout reads a saved layout. A version 1 row (a bare UIState)
// becomes one window, FirstWindow, without a frame or splits, and v1 is
// true: those are still in AppKit's autosave. Entries beyond
// MaxLayoutWindows are dropped.
func DecodeLayout(b []byte) (l Layout, v1 bool, err error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return Layout{Version: LayoutVersion}, false, nil
	}

	var probe struct {
		Version int `json:"version"`
	}

	if err := json.Unmarshal(b, &probe); err != nil {
		return Layout{Version: LayoutVersion}, false, fmt.Errorf("store: layout: %w", err)
	}

	if probe.Version < LayoutVersion {
		var ui UIState
		if err := json.Unmarshal(b, &ui); err != nil {
			return Layout{Version: LayoutVersion}, false, fmt.Errorf("store: layout: %w", err)
		}

		return Layout{
			Version: LayoutVersion, Key: FirstWindow,
			Windows: []WindowLayout{{ID: FirstWindow, Tab: FirstWindow, UI: ui}},
		}, true, nil
	}

	if err := json.Unmarshal(b, &l); err != nil {
		return Layout{Version: LayoutVersion}, false, fmt.Errorf("store: layout: %w", err)
	}

	if len(l.Windows) > MaxLayoutWindows {
		l.Windows = l.Windows[:MaxLayoutWindows]
	}

	if len(l.PickerSources) > MaxPickerSources {
		keys := make([]string, 0, len(l.PickerSources))
		for k := range l.PickerSources {
			keys = append(keys, k)
		}

		slices.Sort(keys)

		capped := make(map[string]bool, MaxPickerSources)
		for _, k := range keys[:MaxPickerSources] {
			capped[k] = l.PickerSources[k]
		}

		l.PickerSources = capped
	}

	return l, false, nil
}

// EncodeLayout encodes the layout canonically, so equal layouts encode to
// equal bytes (callers skip writes that would change nothing).
func EncodeLayout(l Layout) ([]byte, error) {
	l.Version = LayoutVersion

	b, err := json.Marshal(l)
	if err != nil {
		return nil, fmt.Errorf("store: layout: %w", err)
	}

	return b, nil
}

// LoadLayout reads the saved layout (an empty one if none was saved);
// v1 reports a version 1 row (see DecodeLayout).
func (d *DB) LoadLayout(ctx context.Context) (l Layout, v1 bool, err error) {
	v, err := d.Meta(ctx, uiStateKey)
	if err != nil {
		return Layout{Version: LayoutVersion}, false, err
	}

	return DecodeLayout([]byte(v))
}

// SaveLayout stores the layout as encoded by EncodeLayout.
func (d *DB) SaveLayout(ctx context.Context, encoded []byte) error {
	return d.SetMeta(ctx, uiStateKey, string(encoded))
}

// ViewKey names one window's view state of one query file.
type ViewKey struct {
	Window string
	File   string
}
