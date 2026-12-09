//go:build darwin

package smoke

import (
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/help"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

const (
	nsControlKey = 1 << 18
	nsOptionKey  = 1 << 19
	viewKeyWait  = 2 * time.Second
)

// viewCommandsResult is what the View menu's tab commands, the Show/Hide
// title, the gated Query items and the Help menu did.
type viewCommandsResult struct {
	ChartTab, ResultsTab          int
	Workbooks, Explorer           int
	DetailsSeg, SchemaSeg         int
	TitleShown, TitleCollapsed    string
	Collapsed, ShownAgain         bool
	EndSession, Definition        bool
	FixAll                        fixAllResult
	HelpItems                     int
	HelpServed                    []string
	HelpVisible, HelpClosed       bool
	HelpKey, DefBefore, DefInHelp bool
}

// fixAllResult follows Fix All through a document with a lint marker:
// the marker count comes from the editor page's gutter report.
type fixAllResult struct {
	MarkersBefore, MarkersAfter int
	EnabledBefore, EnabledAfter bool
	Fixed, Ran                  bool
	Text                        string
}

// viewCommandsFlow presses the tab keys, toggles the editor and results
// with ⌃⌘E, reads the gated Query items, runs Fix All on a document with
// a lint marker, and opens and closes the Help window. It runs after
// toolbar-toggles, which leaves a table in the inspector, and restores
// the tabs and the query text it changed.
func viewCommandsFlow(s *ui.Shell) viewCommandsResult {
	var r viewCommandsResult

	var seg0, side0 int

	press := func(key string, flags uint64, done func() bool) {
		onMain(func() { sendKey(s, key, flags) })
		waitMain(viewKeyWait, done)
	}

	onMain(func() { seg0, side0 = s.Inspector.Segment(), s.SidebarSection() })

	ctrlCmd := uint64(nsControlKey | nsCommandKey)

	press("3", ctrlCmd, func() bool { return s.SelectedTab() == ui.TabChart })
	onMain(func() { r.ChartTab = s.SelectedTab() })
	press("1", ctrlCmd, func() bool { return s.SelectedTab() == ui.TabResults })
	onMain(func() { r.ResultsTab = s.SelectedTab() })

	press("1", nsOptionKey|nsCommandKey, func() bool { return s.SidebarSection() == ui.SidebarWorkbooks })
	onMain(func() { r.Workbooks = s.SidebarSection() })
	press("0", nsOptionKey|nsCommandKey, func() bool { return s.SidebarSection() == ui.SidebarExplorer })
	onMain(func() { r.Explorer = s.SidebarSection() })

	allMods := uint64(nsControlKey | nsOptionKey | nsCommandKey)
	press("2", allMods, func() bool { return s.Inspector.Segment() == 1 })
	onMain(func() { r.DetailsSeg = s.Inspector.Segment() })
	press("1", allMods, func() bool { return s.Inspector.Segment() == 0 })
	onMain(func() { r.SchemaSeg = s.Inspector.Segment() })

	viewContentTitle(s, &r, ctrlCmd)
	viewGatedItems(s, &r)
	r.FixAll = viewFixAll(s)
	viewHelp(s, &r)

	onMain(func() {
		s.Inspector.SelectSegment(seg0)
		s.ShowSidebarTab(side0)
		s.SelectTab(ui.TabResults)
	})

	return r
}

// viewContentTitle reads the Editor and Results item's title before and
// after ⌃⌘E, then shows them again with ⌃⌘E.
func viewContentTitle(s *ui.Shell, r *viewCommandsResult, ctrlCmd uint64) {
	title := func() string {
		st, _ := appkit.MenuItemByID(s.NSApp, "bqui.toggleContent")

		return st.Title
	}

	onMain(func() { r.TitleShown = title() })
	onMain(func() { sendKey(s, "e", ctrlCmd) })
	r.Collapsed = waitMain(viewKeyWait, s.ContentCollapsed)
	onMain(func() { r.TitleCollapsed = title() })
	onMain(func() { sendKey(s, "e", ctrlCmd) })
	r.ShownAgain = waitMain(viewKeyWait, func() bool { return !s.ContentCollapsed() })
}

// viewGatedItems reads End Session (session mode off) and Go to
// Definition (explorer focused).
func viewGatedItems(s *ui.Shell, r *viewCommandsResult) {
	onMain(func() {
		s.Explorer.Outline.Focus()
		r.EndSession = s.CommandEnabled("bqui.endSession")
		r.Definition = s.CommandEnabled("bqui.goToDefinition")
	})
}

// viewFixAll puts a query with one CV04 finding (lspFixSQL) in the
// editor, waits for the page to report the marker and Fix All to enable,
// runs Fix All from the Query menu, and waits for the fixed text, no
// marker and a disabled Fix All. The query's text is restored after.
func viewFixAll(s *ui.Shell) fixAllResult {
	var (
		r    fixAllResult
		orig string
	)

	onMain(func() {
		orig = s.Workspace.Tab().SQL
		s.Editor.SetText(lspFixSQL)
	})

	waitMain(lspProbeTimeout, func() bool { return s.Editor.LintMarkers() > 0 && s.CommandEnabled("bqui.fixAll") })
	onMain(func() {
		r.MarkersBefore, r.EnabledBefore = s.Editor.LintMarkers(), s.CommandEnabled("bqui.fixAll")
		r.Ran = performMenu(s, "Query", "Fix All Lint Problems")
	})

	r.Fixed = waitMain(lspProbeTimeout, func() bool {
		return strings.Contains(s.Workspace.Tab().SQL, lspFixed) && s.Editor.LintMarkers() == 0 && !s.CommandEnabled("bqui.fixAll")
	})

	onMain(func() {
		r.MarkersAfter, r.EnabledAfter = s.Editor.LintMarkers(), s.CommandEnabled("bqui.fixAll")
		r.Text = strings.TrimSpace(s.Workspace.Tab().SQL)
		s.Editor.SetText(orig)
	})

	waitMain(viewKeyWait, func() bool { return s.Workspace.Tab().SQL == orig })

	return r
}

// viewHelp opens Help ▸ Keyboard Shortcuts, checks that Go to Definition
// does not reach the editor behind it, and closes the window again.
func viewHelp(s *ui.Shell, r *viewCommandsResult) {
	onMain(func() {
		for _, id := range []string{"bqui.help", "bqui.helpKeyboardShortcuts", "bqui.helpSettings"} {
			if st, ok := appkit.MenuItemByID(s.NSApp, id); ok && st.Enabled {
				r.HelpItems++
			}
		}

		s.Editor.Focus()
		r.DefBefore = s.CommandEnabled("bqui.goToDefinition")
		s.ShowHelp(help.KeyboardShortcuts)
	})

	waitMain(loadTimeout, func() bool {
		_, served := s.HelpWindow()

		return slices.Contains(served, help.KeyboardShortcuts.File())
	})

	onMain(func() {
		var w objc.ID

		w, r.HelpServed = s.HelpWindow()
		r.HelpVisible = w != objc.Nil && objc.Send[bool](w, "isVisible")
		r.HelpKey = w != objc.Nil && objc.Msg(s.NSApp, "keyWindow") == w
		r.DefInHelp = s.CommandEnabled("bqui.goToDefinition")
		s.CloseHelp()
		w, _ = s.HelpWindow()
		r.HelpClosed = w == objc.Nil
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	})
}

func viewCommandsChecks(rep *Report, r viewCommandsResult) {
	rep.check("view-keys-bottom-tabs", r.ChartTab == ui.TabChart && r.ResultsTab == ui.TabResults,
		"⌃⌘3 → tab %d, ⌃⌘1 → tab %d", r.ChartTab, r.ResultsTab)
	rep.check("view-keys-sidebar", r.Workbooks == ui.SidebarWorkbooks && r.Explorer == ui.SidebarExplorer,
		"⌥⌘1 → sidebar %d, ⌥⌘0 → sidebar %d", r.Workbooks, r.Explorer)
	rep.check("view-keys-inspector", r.DetailsSeg == 1 && r.SchemaSeg == 0,
		"⌃⌥⌘2 → segment %d, ⌃⌥⌘1 → segment %d", r.DetailsSeg, r.SchemaSeg)
	rep.check("view-content-title", r.TitleShown == "Hide Editor and Results" && r.Collapsed &&
		r.TitleCollapsed == "Show Editor and Results" && r.ShownAgain,
		"title %q, ⌃⌘E collapsed %v, title %q, shown again %v", r.TitleShown, r.Collapsed, r.TitleCollapsed, r.ShownAgain)
	rep.check("menu-validation", !r.EndSession && !r.Definition,
		"enabled: End Session (session mode off) %v, Go to Definition (explorer focused) %v", r.EndSession, r.Definition)

	f := r.FixAll
	rep.check("menu-fix-all", f.MarkersBefore > 0 && f.EnabledBefore && f.Ran && f.Fixed && f.MarkersAfter == 0 && !f.EnabledAfter,
		"with %s: %d markers, enabled %v; after Fix All %q: %d markers, enabled %v", lspFixCode,
		f.MarkersBefore, f.EnabledBefore, f.Text, f.MarkersAfter, f.EnabledAfter)
	rep.check("help-menu", r.HelpItems == 3 && slices.Contains(r.HelpServed, help.KeyboardShortcuts.File()) && r.HelpVisible && r.HelpClosed,
		"%d enabled items, served %q, window shown %v, closed %v", r.HelpItems, r.HelpServed, r.HelpVisible, r.HelpClosed)
	rep.check("help-editor-commands", r.DefBefore && r.HelpKey && !r.DefInHelp,
		"Go to Definition with the editor focused %v; Help key %v, then enabled %v", r.DefBefore, r.HelpKey, r.DefInHelp)
}
