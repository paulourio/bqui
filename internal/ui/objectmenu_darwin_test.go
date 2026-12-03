//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// menuTitles lists a menu's titles, "-" for separators.
func menuTitles(items []appkit.MenuItem) []string {
	var out []string

	for _, it := range items {
		title := it.Title
		if title == "" {
			title = "-"
		}

		out = append(out, title)
	}

	return out
}

// TestObjectMenuExplorerTitles pins the explorer's object menus, which
// the Workbooks table groups share (Shell.objectMenu).
func TestObjectMenuExplorerTitles(t *testing.T) {
	onMain(t, func() {
		s, err := NewShell(Options{
			Deterministic: true,
			Backend:       &app.FakeBackend{},
			Queries:       &stubQueryBackend{schema: nestedTestBQSchema()},
			Jobs:          &app.FakeBackend{},
			SpillDir:      t.TempDir(),
		})
		if err != nil {
			t.Fatal(err)
		}

		defer objc.Msg(s.Window, "close")

		refresh := appkit.MenuItem{Title: "Refresh"}
		explorer := objectMenuOptions{Refresh: &refresh, Pinned: true}
		starred := explorer
		starred.Starred = true

		for _, tc := range []struct {
			info app.ObjectInfo
			opts objectMenuOptions
			want []string
		}{
			{
				app.ObjectInfo{Kind: app.KindProject, Project: "p"},
				explorer,
				[]string{"Refresh", "-", "Use as Billing Project", "Unpin Project", "Add Project", "-", "Copy ID", "Open in BigQuery Console"},
			},
			{
				app.ObjectInfo{Kind: app.KindDataset, Project: "p", Dataset: "d"},
				explorer,
				[]string{"Add to Starred", "-", "Refresh", "-", "Copy ID", "Copy SQL Reference", "Open in BigQuery Console"},
			},
			{
				app.ObjectInfo{Kind: app.KindDataset, Project: "p", Dataset: "d"},
				starred,
				[]string{"Remove from Starred", "-", "Refresh", "-", "Copy ID", "Copy SQL Reference", "Open in BigQuery Console"},
			},
			{
				app.ObjectInfo{Kind: app.KindView, Project: "p", Dataset: "d", Name: "v"},
				explorer,
				[]string{
					"Query in Current Query", "Query in New Query", "Insert Reference", "-", "Compose in Current Query…", "Compose in New Query…",
					"-", "Refresh Metadata", "-", "Copy ID", "Copy SQL Reference", "Copy Schema as JSON", "Open in BigQuery Console",
				},
			},
			{
				// A model's columns are not a table schema: no Copy Schema as JSON.
				app.ObjectInfo{Kind: app.KindModel, Project: "p", Dataset: "d", Name: "m"},
				explorer,
				[]string{"Copy ID", "Copy SQL Reference", "Open in BigQuery Console"},
			},
			{
				app.ObjectInfo{Kind: app.KindRoutine, Project: "p", Dataset: "d", Name: "r"},
				explorer,
				[]string{"Insert Reference", "-", "Copy ID", "Copy SQL Reference", "Open in BigQuery Console"},
			},
			{
				// The tables tree: no listing Refresh, no pinning, Show in Explorer.
				app.ObjectInfo{Kind: app.KindProject, Project: "p"},
				objectMenuOptions{Reveal: true},
				[]string{"Use as Billing Project", "-", "Copy ID", "Open in BigQuery Console"},
			},
			{
				app.ObjectInfo{Kind: app.KindView, Project: "p", Dataset: "d", Name: "v"},
				objectMenuOptions{Reveal: true},
				[]string{
					"Query in Current Query", "Query in New Query", "Insert Reference", "-", "Compose in Current Query…", "Compose in New Query…",
					"-", "Refresh Metadata", "-", "Copy ID", "Copy SQL Reference", "Copy Schema as JSON", "Open in BigQuery Console",
					"-", "Show in Explorer",
				},
			},
		} {
			if got := menuTitles(s.objectMenu(tc.info, tc.opts)); !slices.Equal(got, tc.want) {
				t.Errorf("%v %+v:\n got %q\nwant %q", tc.info.Kind, tc.opts, got, tc.want)
			}
		}

		// Query in Current Query appends to the document, so a job's
		// read-only SQL disables it; Query in New Query stays.
		view := app.ObjectInfo{Kind: app.KindView, Project: "p", Dataset: "d", Name: "v"}
		enabled := func(title string) bool {
			for _, it := range s.objectMenu(view, explorer) {
				if it.Title == title {
					return it.Enabled == nil || it.Enabled()
				}
			}

			t.Fatalf("no %q item", title)

			return false
		}

		if !enabled("Query in Current Query") {
			t.Error("Query in Current Query disabled on an editable query")
		}

		s.readOnly = true

		if enabled("Query in Current Query") || !enabled("Query in New Query") {
			t.Errorf("read-only: current %v, new %v", enabled("Query in Current Query"), enabled("Query in New Query"))
		}

		s.readOnly = false
	})
}
