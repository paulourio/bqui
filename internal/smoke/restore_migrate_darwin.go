//go:build darwin

package smoke

import (
	"context"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

// RestoreMigrate starts from what bqui saved before layout version 2: a
// bare UIState row and the window frame and split sizes in AppKit's
// autosave.
const RestoreMigrate = "migrate"

// The layout SeedVersion1Layout writes and restoreMigrateCheck expects. The
// window fits the VM's 1280×769 screen: AppKit shrinks a larger saved
// frame to the screen.
const (
	migrateWidth, migrateHeight = 1000.0, 600.0
	migrateSidebar              = 260.0
	migrateEditor               = 300.0
	migrateTolerance            = 2.0
)

// SeedVersion1Layout writes a version 1 layout row and the AppKit autosave
// keys under suffix, as bqui left them before layout version 2. The
// inspector was collapsed; AppKit's autosave restored that itself.
func SeedVersion1Layout(db *store.DB, suffix string) error {
	if err := db.SetMeta(context.Background(), "ui_state", `{"sidebar":"workbooks","bottomTab":"json"}`); err != nil {
		return err
	}

	win, mainSplit, editorSplit := ui.AutosaveKeys(suffix)
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 6, 64) }
	frame := func(x, y, w, h float64, collapsed string) objc.ID {
		return objc.String(strings.Join([]string{f(x), f(y), f(w), f(h), collapsed, "NO"}, ", "))
	}

	appkit.SetDefault(win, objc.String("140 90 1000 600 0 0 1280 800"))
	appkit.SetDefault(mainSplit, objc.Array(
		frame(0, 0, migrateSidebar, migrateHeight, "NO"),
		frame(migrateSidebar+1, 0, 600, migrateHeight, "NO"),
		frame(migrateSidebar+602, 0, 317, migrateHeight, "YES"),
	))
	appkit.SetDefault(editorSplit, objc.Array(
		frame(0, 0, 600, migrateEditor, "NO"),
		frame(0, migrateEditor+1, 600, 400, "NO"),
	))

	return nil
}

// restoreMigrateCheck verifies the launch that read the seeded version 1
// layout: panes from the row, frame and splits from AppKit's keys, the
// keys removed, and the layout written back as version 2.
func restoreMigrateCheck(s *ui.Shell, dir string, rep *Report) {
	rep.check("restore-migrate-autosave", s.State.FromAutosave(), "launch read AppKit's autosave: %v", s.State.FromAutosave())

	var (
		side, tab                   int
		frame                       appkit.Rect
		sidebar, editor             float64
		sideCollapsed, inspCollapse bool
		keysLeft                    []string
	)

	onMain(func() {
		side, tab = s.SideTabs().Selected(), s.Tabs().Selected()
		frame = objc.Send[appkit.Rect](s.Window, "frame")
		sidebar, sideCollapsed, inspCollapse = s.SidebarWidth()
		editor, _ = s.SplitPositions()

		win, mainSplit, editorSplit := ui.AutosaveKeys(s.AutosaveSuffix())
		for _, k := range []string{win, mainSplit, editorSplit} {
			if appkit.HasDefault(k) {
				keysLeft = append(keysLeft, k)
			}
		}
	})

	near := func(a, b float64) bool { return math.Abs(a-b) <= migrateTolerance }

	rep.check("restore-migrate-panes", side == ui.SidebarWorkbooks && tab == ui.TabJSON, "sidebar %d, bottom tab %d", side, tab)
	rep.check("restore-migrate-frame", near(frame.Size.Width, migrateWidth) && near(frame.Size.Height, migrateHeight),
		"window %.0f×%.0f, want %.0f×%.0f", frame.Size.Width, frame.Size.Height, migrateWidth, migrateHeight)
	rep.check("restore-migrate-splits", near(sidebar, migrateSidebar) && near(editor, migrateEditor) && !sideCollapsed && inspCollapse,
		"sidebar %.0f (want %.0f), editor %.0f (want %.0f), sidebar collapsed %v, inspector collapsed %v (want true)",
		sidebar, migrateSidebar, editor, migrateEditor, sideCollapsed, inspCollapse)
	rep.check("restore-migrate-keys-removed", len(keysLeft) == 0, "AppKit keys left: %v", keysLeft)

	if err := s.State.Flush(); err != nil {
		rep.check("restore-migrate-saved", false, "flush: %v", err)

		return
	}

	db, err := store.Open(filepath.Join(dir, "state", "bqui.db"))
	if err != nil {
		rep.check("restore-migrate-saved", false, "open: %v", err)

		return
	}
	defer db.Close()

	l, v1, err := db.LoadLayout(context.Background())
	w, ok := l.Window(store.FirstWindow)
	saved := err == nil && !v1 && ok && w.Frame != "" && w.Splits != nil &&
		near(w.Splits.Editor, migrateEditor) && w.Splits.InspectorCollapsed && w.UI.Sidebar == "workbooks"
	rep.check("restore-migrate-saved", saved, "layout v1 %v, window %+v, %v", v1, w, err)

	// The saved database took the column styles migration.
	_, err = db.ColumnStyles(context.Background(), "restore-migrate")
	rep.check("restore-migrate-column-styles", err == nil, "%s", errText(err))
}
