//go:build darwin

package smoke

import (
	"slices"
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
	ChartTab, ResultsTab, JobTabAfter int
	JobTabEnabled                     bool
	Workbooks, Explorer               int
	DetailsSeg, SchemaSeg             int
	TitleShown, TitleCollapsed        string
	Collapsed, ShownAgain             bool
	EndSession, FixAll, Definition    bool
	LintMarkers                       int
	HelpItems                         int
	HelpServed                        []string
	HelpVisible, HelpClosed           bool
}

// viewCommandsFlow presses the tab keys, toggles the editor and results
// with ⌃⌘E, reads the gated Query items, and opens and closes the Help
// window. It runs after toolbar-toggles, which leaves a table in the
// inspector, and restores the tabs it changed.
func viewCommandsFlow(s *ui.Shell) viewCommandsResult {
	var r viewCommandsResult

	var seg0, side0 int

	press := func(key string, flags uint64, done func() bool) {
		onMain(func() { sendKey(s, key, flags) })
		waitMain(viewKeyWait, done)
	}

	onMain(func() {
		seg0, side0 = s.Inspector.Segment(), s.SidebarTab()
		r.JobTabEnabled = s.CommandEnabled("bqui.showExecutionDetails")
	})

	ctrlCmd := uint64(nsControlKey | nsCommandKey)

	press("3", ctrlCmd, func() bool { return s.Tabs().Selected() == ui.TabChart })
	onMain(func() { r.ChartTab = s.Tabs().Selected() })
	press("1", ctrlCmd, func() bool { return s.Tabs().Selected() == ui.TabResults })
	onMain(func() { r.ResultsTab = s.Tabs().Selected() })

	if !r.JobTabEnabled { // a disabled tab's key beeps and leaves Results
		onMain(func() { sendKey(s, "4", ctrlCmd) })
		time.Sleep(200 * time.Millisecond)
	}

	onMain(func() { r.JobTabAfter = s.Tabs().Selected() })

	press("1", nsOptionKey|nsCommandKey, func() bool { return s.SidebarTab() == ui.SidebarWorkbooks })
	onMain(func() { r.Workbooks = s.SidebarTab() })
	press("0", nsOptionKey|nsCommandKey, func() bool { return s.SidebarTab() == ui.SidebarExplorer })
	onMain(func() { r.Explorer = s.SidebarTab() })

	allMods := uint64(nsControlKey | nsOptionKey | nsCommandKey)
	press("2", allMods, func() bool { return s.Inspector.Segment() == 1 })
	onMain(func() { r.DetailsSeg = s.Inspector.Segment() })
	press("1", allMods, func() bool { return s.Inspector.Segment() == 0 })
	onMain(func() { r.SchemaSeg = s.Inspector.Segment() })

	viewContentTitle(s, &r, ctrlCmd)
	viewGatedItems(s, &r)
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

// viewGatedItems reads End Session (session mode off), Fix All (on
// only with the lint markers the page reported) and Go to Definition
// (explorer focused).
func viewGatedItems(s *ui.Shell, r *viewCommandsResult) {
	onMain(func() {
		s.Explorer.Outline.Focus()
		r.EndSession = s.CommandEnabled("bqui.endSession")
		r.FixAll = s.CommandEnabled("bqui.fixAll")
		r.LintMarkers = s.Editor.LintMarkers()
		r.Definition = s.CommandEnabled("bqui.goToDefinition")
	})
}

// viewHelp opens Help ▸ Keyboard Shortcuts and closes the window again.
func viewHelp(s *ui.Shell, r *viewCommandsResult) {
	onMain(func() {
		for _, id := range []string{"bqui.help", "bqui.helpKeyboardShortcuts", "bqui.helpSettings"} {
			if st, ok := appkit.MenuItemByID(s.NSApp, id); ok && st.Enabled {
				r.HelpItems++
			}
		}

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
		s.CloseHelp()
		w, _ = s.HelpWindow()
		r.HelpClosed = w == objc.Nil
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	})
}

func viewCommandsChecks(rep *Report, r viewCommandsResult) {
	rep.check("view-keys-bottom-tabs", r.ChartTab == ui.TabChart && r.ResultsTab == ui.TabResults &&
		(r.JobTabEnabled || r.JobTabAfter == ui.TabResults),
		"⌃⌘3 → tab %d, ⌃⌘1 → tab %d; job tab enabled %v, after ⌃⌘4 tab %d", r.ChartTab, r.ResultsTab, r.JobTabEnabled, r.JobTabAfter)
	rep.check("view-keys-sidebar", r.Workbooks == ui.SidebarWorkbooks && r.Explorer == ui.SidebarExplorer,
		"⌥⌘1 → sidebar %d, ⌥⌘0 → sidebar %d", r.Workbooks, r.Explorer)
	rep.check("view-keys-inspector", r.DetailsSeg == 1 && r.SchemaSeg == 0,
		"⌃⌥⌘2 → segment %d, ⌃⌥⌘1 → segment %d", r.DetailsSeg, r.SchemaSeg)
	rep.check("view-content-title", r.TitleShown == "Hide Editor and Results" && r.Collapsed &&
		r.TitleCollapsed == "Show Editor and Results" && r.ShownAgain,
		"title %q, ⌃⌘E collapsed %v, title %q, shown again %v", r.TitleShown, r.Collapsed, r.TitleCollapsed, r.ShownAgain)
	rep.check("menu-validation", !r.EndSession && r.FixAll == (r.LintMarkers > 0) && !r.Definition,
		"enabled: End Session (session mode off) %v, Fix All %v with %d lint markers, Go to Definition (explorer focused) %v",
		r.EndSession, r.FixAll, r.LintMarkers, r.Definition)
	rep.check("help-menu", r.HelpItems == 3 && slices.Contains(r.HelpServed, help.KeyboardShortcuts.File()) && r.HelpVisible && r.HelpClosed,
		"%d enabled items, served %q, window shown %v, closed %v", r.HelpItems, r.HelpServed, r.HelpVisible, r.HelpClosed)
}
