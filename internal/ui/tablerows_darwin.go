//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
)

// tableObject is the object behind a table reference: the kind the
// explorer lists for it, or a table when the explorer does not list it.
func (s *Shell) tableObject(ref bq.TableRef) app.ObjectInfo {
	if info, ok := s.explorerObject(ref.Project, ref.Dataset, ref.Table); ok && info.Kind != app.KindPlaceholder {
		return info
	}

	return app.ObjectInfo{Kind: app.KindTable, Project: ref.Project, Dataset: ref.Dataset, Name: ref.Table}
}

// tableButtons are the buttons beside a details row naming ref: Copy ID
// and Preview (in the inspector, which opens if collapsed).
func (s *Shell) tableButtons(ref bq.TableRef) []appkit.CellButton {
	return []appkit.CellButton{
		{Icon: appkit.Icon{Symbol: "doc.on.doc"}, Tip: "Copy ID", Run: func() { appkit.CopyToPasteboard(ref.String()) }},
		{Icon: appkit.Icon{Symbol: "eye"}, Tip: "Preview", Run: func() { s.Preview(s.tableObject(ref)) }},
	}
}

// tableMenu is the context menu of a details row naming ref: its buttons'
// actions plus Open in New Window.
func (s *Shell) tableMenu(ref bq.TableRef) []appkit.MenuItem {
	buttons := s.tableButtons(ref)
	items := make([]appkit.MenuItem, 0, len(buttons)+1)

	for _, b := range buttons {
		items = append(items, appkit.MenuItem{Title: b.Tip, Symbol: b.Icon.Symbol, Run: b.Run})
	}

	return append(items, appkit.MenuItem{
		Title: openWindowTitle, Symbol: "macwindow.badge.plus",
		Run: func() { s.OpenObjectInspectorWindow(s.tableObject(ref)) },
	})
}
