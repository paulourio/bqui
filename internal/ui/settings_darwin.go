//go:build darwin

package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/logs"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/settings"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/tomledit"
	"github.com/paulourio/bqui/internal/webkit"
)

const (
	settingsWidth   = 880.0
	settingsHeight  = 640.0
	settingsInset   = 16.0
	settingsSidebar = 150.0
	// The sidebar's section rows: a rounded box around each link, which
	// the shown section's fills with the accent color, as a macOS
	// settings sidebar marks its selection (and as the main sidebar marks
	// the open query).
	settingsPillPad    = 8.0
	settingsPillPadY   = 3.0
	settingsPillRadius = 6.0
	settingsPillFill   = 0.22
	// settingsKeySize is the label keys' monospaced text size.
	settingsKeySize = 12.0
	settingsField   = 260.0
	// maxSettingsWorkbooks bounds the workbooks the Workbook menu lists.
	maxSettingsWorkbooks = 500
	// sectionThisMac is the User tab's group for settings.json values.
	sectionThisMac = "This Mac"
	// sectionCompose ends with the running agents (settings.SectionTitle
	// of ui.compose).
	sectionCompose = "Compose"
	// agentsWords are what a search may match to keep the agents line.
	agentsWords = "compose running agents stop"
	// Return values of NSAlert's first three buttons.
	alertFirst  = 1000
	alertSecond = 1001
)

// Views of the Settings window: the list of settings, or the file's TOML.
const (
	settingsModeList = iota
	settingsModeTOML
)

// prefsWindow is the Settings window: tabs for the User, Library and
// Workbook files, a searchable list of their settings, and a TOML view in
// Monaco. The model is package settings; this type only draws it.
type prefsWindow struct {
	// s is the window that first opened Settings; the open query comes
	// from the main window (s.Main()), since s may have closed since.
	s      *Shell
	window objc.ID
	// bound is the window whose library and open query the Library and
	// Workbook tabs show, bound each time Settings is shown, so a write
	// and its reload stay on that library while another window is main.
	bound *Shell

	tabs     *appkit.Segmented
	workbook objc.ID // pop-up: which workbook the Workbook tab edits
	modes    *appkit.Segmented
	search   objc.ID
	count    objc.ID
	// status says what the last write did, until the tab changes.
	status  objc.ID
	banner  *appkit.Banner
	header  objc.ID
	content objc.ID
	webHost objc.ID
	// panes are the tabs' lists, built once; pane is the shown one.
	panes [3]*settingsPane
	pane  *settingsPane

	// The TOML view exists only while the window is open and has shown it.
	web          *webkit.WebView
	page         *editor.SettingsPage
	dirty        bool
	tomlReadOnly bool
	// afterSave continues the action that asked to save the TOML view.
	afterSave func()
	// confirm asks a question with buttons (appkit.Confirm; smoke checks
	// answer it instead).
	confirm func(message, info string, buttons ...string) int

	// This Mac: location and dataset, kept in settings.json.
	fields  []objc.ID
	message objc.ID
	mac     objc.ID
	macCell objc.ID

	// The Compose section's running agents and Stop.
	agents       objc.ID
	agentsCell   objc.ID
	agentsStatus objc.ID

	tabList   []settings.Tab
	workbooks []string // workbook folders, for the pop-up
	wbIndex   int
	view      *settings.View
	query     string
}

// settingsPane is one tab's list and sidebar. The list is a view-based
// table: AppKit asks only for the rows it shows, and a row's views are made
// on its first display and kept (rows) for the window's life, so a tab
// costs the layout of its visible rows, not of all about 60.
type settingsPane struct {
	list     *appkit.ViewList
	side     objc.ID
	sections []string
	// items are the shown entries, in order, after the search.
	items   []paneItem
	rows    map[string]*settingRow
	headers map[string]objc.ID
	// searching is whether the search shows results; searchOffset is the
	// scroll position to return to when it is cleared.
	searching    bool
	searchOffset float64
	// links are the sidebar's links, one per section, each in its pill;
	// current is the section the list shows, whose pill is filled.
	links   []objc.ID
	pills   []*appkit.TintBox
	current string
	// jumping is set while a link scrolls the list, so that its scroll
	// does not move the emphasis.
	jumping bool
}

// paneItem is one entry of a pane's list: a section header, the This Mac
// group, or a setting.
type paneItem struct {
	header string
	mac    bool
	agents bool // the running Compose agents and Stop
	path   string
}

// settingRow is the views of one setting.
type settingRow struct {
	setting settings.Setting
	view    objc.ID
	marker  objc.ID
	reset   objc.ID
	control objc.ID
	// stepper steps a whole number with a small range (stepperMaxRange)
	// beside its field; nil for other settings.
	stepper objc.ID
	// state shows a check box's value as text where the file cannot change
	// it, in place of the disabled box.
	state objc.ID
	error objc.ID
	// errShown is set while error is up; its row's height follows it.
	errShown bool
	// problem shows the last failure to read the setting's table, for the
	// PARTITIONS copy setting only (copyProblemPath); nil for other rows.
	problem objc.ID
	// cell wraps view for the list (retained for the window's life).
	cell objc.ID
	// labels holds one line per effective label and the Add line; its
	// controls' targets are released when it is refilled.
	labels       objc.ID
	labelTargets []objc.ID
	// labelsShown are the labels the lines were built for. A write that
	// leaves them unchanged keeps the lines: rebuilding them would detach
	// the field the user just clicked, so its click would be lost.
	labelsShown    []settings.Label
	labelsEditable bool
	labelsMade     bool
	// enum is what a pop-up lists now: the agent menu follows the
	// profiles the user file defines.
	enum []string
	// desc shows the description: its excerpt, or all of full once
	// expanded. more is the Show more/less link, set for a long one.
	desc     objc.ID
	more     objc.ID
	full     string
	expanded bool
}

// descriptionLimit is how many characters a description shows before
// Show more; the rest is one click away.
const descriptionLimit = 140

// refreshItem re-measures the first entry that match selects, after its
// content changed height. Entries not shown are left alone.
func (pn *settingsPane) refreshItem(match func(paneItem) bool) {
	if i := slices.IndexFunc(pn.items, match); i >= 0 {
		pn.list.RefreshRow(i)
	}
}

// PreferencesWindow is the Settings window, once shown (smoke checks).
func (s *Shell) PreferencesWindow() objc.ID {
	if s.prefs == nil {
		return objc.Nil
	}

	return s.prefs.window
}

// PreferencesMessageView returns the This Mac message label (smoke checks).
func (s *Shell) PreferencesMessageView() objc.ID {
	if s.prefs == nil {
		return objc.Nil
	}

	return s.prefs.message
}

// ShowPreferences opens the Settings window on the User tab, created on
// first use, with the Library and Workbook tabs following the open query.
func (s *Shell) ShowPreferences() {
	if s.prefs == nil {
		s.prefs = s.newPrefsWindow()
	}

	p := s.prefs
	p.bound = s
	p.followOpenQuery()
	s.scanFontFamilies() // fonts installed since the last scan join the lists

	t := s.settings.Prefs.Text()
	for i, v := range []string{t.Location, t.DefaultDataset} {
		appkit.SetString(p.fields[i], v)
	}

	p.setMessage("")
	p.selectTab(p.tabs.Selected())
	s.refreshAgentsStatus()

	if !objc.Send[bool](p.window, "isVisible") {
		objc.Msg(p.window, "center")
	}

	objc.Msg(p.window, "makeKeyAndOrderFront:", objc.Nil)
	// The search field takes the keys, as in System Settings; the window
	// would otherwise ring its first control (the User tab).
	objc.Msg(p.window, "makeFirstResponder:", p.search)
}

func (s *Shell) newPrefsWindow() *prefsWindow {
	p := &prefsWindow{s: s, confirm: appkit.Confirm}
	p.window = appkit.NewPlainWindow(AppName+" Settings", appkit.MakeRect(0, 0, settingsWidth, settingsHeight))
	objc.Msg(p.window, "setContentMinSize:", objc.Size{Width: 640, Height: 420})
	appkit.SetIdentifier(objc.Msg(p.window, "contentView"), "settings")

	p.tabs = appkit.NewSegmented([]string{"User", "Library", "Workbook"}, p.selectTab)
	appkit.SetIdentifier(p.tabs.View, "settings-tabs")
	p.workbook = appkit.PopUp(nil, -1, p.selectWorkbook)
	p.modes = appkit.NewSegmented([]string{"Settings", "TOML"}, p.selectMode)
	appkit.SetIdentifier(p.modes.View, "settings-mode")

	spacer := appkit.NewView()
	appkit.SetHuggingPriority(spacer, 0, 1)

	top := appkit.HStack(8, p.tabs.View, p.workbook, spacer, p.modes.View)

	p.search = appkit.NewSearchField("Search settings", p.filter)
	appkit.SetIdentifier(p.search, "settings-search")
	p.count = appkit.SecondaryLabel("")
	appkit.SetHuggingPriority(p.count, 0, 750)
	p.status = appkit.SecondaryLabel("")
	appkit.SetHuggingPriority(p.status, 0, 750)
	appkit.SetHidden(p.status, true)
	appkit.SetIdentifier(p.status, "settings-status")
	searchRow := appkit.HStack(10, p.search, p.count, p.status)
	appkit.SetHuggingPriority(p.search, 0, 1)

	p.banner = appkit.NewBanner()
	p.banner.Hide()

	p.header = appkit.VStack(8, 0, top, searchRow, p.banner.View)

	p.webHost = appkit.NewView()
	appkit.SetIdentifier(p.webHost, "settings-toml")
	appkit.SetHidden(p.webHost, true)

	content := objc.Msg(p.window, "contentView")
	p.content = content

	for _, v := range []objc.ID{p.header, p.webHost} {
		appkit.UseAutoLayout(v)
		objc.Msg(content, "addSubview:", v)
	}

	c := appkit.Anchor
	appkit.Activate(
		appkit.Equal(c(p.header, "topAnchor"), c(content, "topAnchor"), 12),
		appkit.Equal(c(p.header, "leadingAnchor"), c(content, "leadingAnchor"), settingsInset),
		appkit.Equal(c(p.header, "trailingAnchor"), c(content, "trailingAnchor"), -settingsInset),

		appkit.Equal(c(p.webHost, "topAnchor"), c(p.header, "bottomAnchor"), 10),
		appkit.Equal(c(p.webHost, "leadingAnchor"), c(content, "leadingAnchor"), 0),
		appkit.Equal(c(p.webHost, "trailingAnchor"), c(content, "trailingAnchor"), 0),
		appkit.Equal(c(p.webHost, "bottomAnchor"), c(content, "bottomAnchor"), 0),
	)

	p.buildThisMac()
	p.buildAgents()

	appkit.SetKeyEquivalentHandler(p.window, p.keyEquivalent)
	appkit.SetWindowCloseHandlers(p.window, appkit.WindowCloseHandlers{ShouldClose: p.shouldClose, WillClose: p.closed})

	return p
}

// buildThisMac makes the User tab's settings.json group once; selectTab
// shows it on the User tab only.
func (p *prefsWindow) buildThisMac() {
	labels := []string{"Default location", "Default dataset"}
	placeholders := []string{"Automatic (where the data lives)", "project.dataset"}

	views := []objc.ID{appkit.SecondaryLabel("Kept by bqui on this Mac, not in config.toml.")}

	for i, l := range labels {
		f := appkit.TextField(placeholders[i], settingsField)
		p.fields = append(p.fields, f)
		views = append(views, appkit.HStack(8, rowTitle(l, 140), f))
	}

	p.message = appkit.WrappingLabel("", 0)
	objc.Msg(p.message, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	appkit.UseAutoLayout(p.message)
	appkit.Activate(appkit.EqualConst(appkit.Anchor(p.message, "widthAnchor"), settingsField+148))

	apply := appkit.Button("Apply", p.applyThisMac)
	logsButton := appkit.Button("Open Logs Folder", func() {
		if dir, err := logs.DefaultDir(); err == nil {
			appkit.RevealInFinder(dir)
		}
	})

	views = append(views, p.message, appkit.HStack(8, apply, logsButton))
	// The window keeps this group across rebuilds, which remove it from
	// the list on the folder tabs, so it holds its own reference.
	p.mac = objc.Retain(appkit.LeadingStack(8, views...))
	objc.Msg(p.mac, "setEdgeInsets:", objc.EdgeInsets{Bottom: 8})
}

// buildAgents makes the Compose section's line of running agents and its
// Stop button once.
func (p *prefsWindow) buildAgents() {
	p.agentsStatus = appkit.SecondaryLabel("")
	appkit.SetIdentifier(p.agentsStatus, "settings-compose-agents")

	stop := appkit.Button("Stop Agents Now", func() { p.shell().StopComposeAgents() })
	p.agents = objc.Retain(appkit.LeadingStack(8, appkit.HStack(8, rowTitle("Running agents", 140), p.agentsStatus), stop))
	objc.Msg(p.agents, "setEdgeInsets:", objc.EdgeInsets{Bottom: 8})
}

// shell returns the live main window, falling back to the window that opened
// Settings when every editor window has closed.
func (p *prefsWindow) shell() *Shell {
	if m := p.s.Main(); m != nil {
		return m
	}

	return p.s
}

// libraryShell is the window whose library the tabs show: the one bound
// when Settings was last shown, or, once it has closed, the main window.
func (p *prefsWindow) libraryShell() *Shell {
	if b := p.bound; b != nil && !b.closing && !b.closed {
		return b
	}

	return p.shell()
}

func rowTitle(text string, width float64) objc.ID {
	l := appkit.Label(text, 0)
	appkit.UseAutoLayout(l)
	appkit.Activate(appkit.EqualConst(appkit.Anchor(l, "widthAnchor"), width))

	return l
}

// followOpenQuery populates the folder selector with any enclosing .git anchor
// above lib.Root, the pruned query folder tree, direct non-skipped top-level
// folders, and the open query's ancestor chain, pointing at the open query's
// folder.
func (p *prefsWindow) followOpenQuery() {
	p.workbooks = nil
	s := p.libraryShell()

	lib := s.Workspace.Library()
	if lib == nil || lib.Root == "" {
		return
	}

	doc := s.Workspace.DocPath()
	paths, names, truncated := collectSettingsFolders(lib, doc)
	p.workbooks = paths

	if truncated {
		names = append(names, fmt.Sprintf("(only the first %d folders are listed)", maxSettingsWorkbooks))
	}

	appkit.SetPopUpItems(p.workbook, names, -1)
	objc.Msg(p.workbook, "setAutoenablesItems:", !truncated)
	if truncated {
		if item := objc.Msg(p.workbook, "itemAtIndex:", int64(len(names)-1)); item != objc.Nil {
			objc.Msg(item, "setEnabled:", false)
		}
	}

	p.wbIndex = 0
	if doc != "" {
		if i := slices.Index(p.workbooks, filepath.Clean(filepath.Dir(doc))); i >= 0 {
			p.wbIndex = i
		}
	}

	appkit.SelectPopUp(p.workbook, p.wbIndex)
}

func collectSettingsFolders(lib *store.Library, doc string) (paths, names []string, truncated bool) {
	seen := map[string]bool{}
	cleanRoot := filepath.Clean(lib.Root)

	add := func(dir, label string) {
		clean := filepath.Clean(dir)
		if clean == cleanRoot || seen[clean] {
			return
		}

		if len(paths) >= maxSettingsWorkbooks {
			truncated = true

			return
		}

		seen[clean] = true
		paths = append(paths, clean)
		names = append(names, label)
	}

	if anchor := lib.Anchor(); anchor != "" && store.CanonicalPath(anchor) != store.CanonicalPath(lib.Root) {
		add(anchor, "Repo: "+filepath.Base(anchor))
	}

	tree := lib.ReadTree(context.Background(), store.TreeLimits{
		MaxEntries:       store.DefaultTreeLimits.MaxEntries,
		MaxDepth:         store.DefaultTreeLimits.MaxDepth,
		MaxFolderEntries: lib.FolderLimit(),
	})
	addSettingsTreeDirs(tree.Dirs, add)

	if entries, topTrunc, err := fsbound.ReadDir(lib.Root, maxSettingsWorkbooks); err == nil {
		truncated = truncated || topTrunc
		for _, e := range entries {
			if e.IsDir() && !fsbound.SkipDir(e.Name()) {
				add(filepath.Join(lib.Root, e.Name()), e.Name())
			}
		}
	}

	addSettingsDocAncestors(lib.Root, doc, add)

	return paths, names, truncated
}

func addSettingsTreeDirs(dirs []store.DirNode, add func(dir, label string)) {
	for _, d := range dirs {
		add(d.Path, d.RelDir)
		addSettingsTreeDirs(d.Dirs, add)
	}
}

func addSettingsDocAncestors(root, doc string, add func(dir, label string)) {
	if doc == "" {
		return
	}

	rel, err := filepath.Rel(root, filepath.Dir(doc))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i := 1; i <= len(parts); i++ {
		subRel := strings.Join(parts[:i], "/")
		add(filepath.Join(root, filepath.FromSlash(subRel)), subRel)
	}
}

// env builds the tabs and the reference query of the selected tab, for
// the library of the window Settings is bound to.
func (p *prefsWindow) env(level settings.Level) (settings.Env, settings.Tab) {
	s := p.libraryShell()

	user := settings.Tab{Level: settings.LevelUser, Path: s.opts.Config.UserConfigPath()}
	p.tabList = []settings.Tab{user}

	doc := s.Workspace.DocPath()
	ref := doc

	var lib, wb settings.Tab

	if l := s.Workspace.Library(); l != nil && l.Root != "" {
		lib = settings.FolderTab(settings.LevelLibrary, l.Root)
		p.tabList = append(p.tabList, lib)

		if ref == "" {
			ref = filepath.Join(l.Root, "untitled.sql")
		}
	}

	if p.wbIndex < len(p.workbooks) {
		wb = settings.FolderTab(settings.LevelWorkbook, p.workbooks[p.wbIndex])
		p.tabList = append(p.tabList, wb)
	}

	tab := user

	switch level {
	case settings.LevelLibrary:
		tab = lib

		if lib.Dir != "" && !strings.HasPrefix(ref, lib.Dir+string(filepath.Separator)) {
			ref = filepath.Join(lib.Dir, "untitled.sql")
		}
	case settings.LevelWorkbook:
		tab = wb

		if wb.Dir != "" && !strings.HasPrefix(ref, wb.Dir+string(filepath.Separator)) {
			ref = filepath.Join(wb.Dir, "untitled.sql")
		}
	case settings.LevelUser:
	}

	return settings.Env{Loader: s.opts.Config, Ref: ref, Billing: s.BillingProject(), Tabs: p.tabList}, tab
}

// selectTab loads a tab's file and rebuilds the list. A dirty TOML buffer
// is saved or discarded first.
func (p *prefsWindow) selectTab(i int) {
	p.flash("")

	if !p.resolveDirty(func() { p.selectTab(i) }) {
		if p.view != nil {
			p.tabs.Select(int(p.view.Tab.Level))
		}

		return
	}

	p.loadTab(i)
}

func (p *prefsWindow) selectWorkbook(i int) {
	if i < 0 || i >= len(p.workbooks) {
		appkit.SelectPopUp(p.workbook, p.wbIndex)

		return
	}

	if i == p.wbIndex && p.view != nil && p.view.Tab.Level == settings.LevelWorkbook {
		return
	}

	p.flash("")

	if !p.resolveDirty(func() { p.selectWorkbook(i) }) {
		appkit.SelectPopUp(p.workbook, p.wbIndex)

		return
	}

	p.wbIndex = i
	appkit.SelectPopUp(p.workbook, i)
	p.loadTab(int(settings.LevelWorkbook))
}

func (p *prefsWindow) loadTab(i int) {
	p.tabs.Select(i)
	level := settings.Level(i)

	env, tab := p.env(level)
	if tab.Path == "" && level != settings.LevelUser {
		p.view = nil
		p.showBanner("No "+level.String()+" folder", "Open a query in a library to edit its folder settings.", "")
		p.rebuild()

		return
	}

	p.view = settings.Load(env, tab)
	p.tabs.SetSegmentLabel(1, tabLabel(p.tabList, settings.LevelLibrary))
	p.tabs.SetSegmentLabel(2, "Workbook")
	p.tabs.FitWidths(18, 60)
	appkit.SetHidden(p.workbook, level != settings.LevelWorkbook || len(p.workbooks) == 0)

	p.rebuild()
	p.showViewBanner()

	if p.modes.Selected() == settingsModeTOML {
		p.showTOML(0)
	}
}

func tabLabel(tabs []settings.Tab, level settings.Level) string {
	for _, t := range tabs {
		if t.Level == level {
			return t.Name()
		}
	}

	return level.String()
}

// showViewBanner explains a read-only or unresolved view, or hides the
// banner.
func (p *prefsWindow) showViewBanner() {
	v := p.view

	switch {
	case v == nil:
	case v.ReadOnly != "":
		p.showBanner("This file can only be edited as text", v.ReadOnly, v.Tab.Path)
	case v.Unresolved != "":
		p.showBanner("The settings that apply could not be resolved", v.Unresolved, "Values shown are this file's only.")
	case !v.Stamp.Exists && v.Tab.Level == settings.LevelUser:
		p.banner.ShowNote("You have no user settings file yet", "The first change creates "+v.Tab.Path+".", "")
	case !v.Stamp.Exists:
		p.banner.ShowNote("This "+strings.ToLower(v.Tab.Level.String())+" has no settings file yet",
			"The first change creates "+v.Tab.Path+". From then on it alone decides the format, lint and cost settings of the queries below it.", "")
	default:
		p.banner.Hide()
	}
}

func (p *prefsWindow) showBanner(title, detail, hint string) {
	p.banner.ShowStyled(title, detail, hint, true)
}

// rebuild shows the current tab's pane with the view's values.
func (p *prefsWindow) rebuild() {
	level := settings.LevelUser
	if p.view != nil {
		level = p.view.Tab.Level
	}

	p.pane = p.paneFor(level)

	if p.view != nil {
		p.refill()
	}

	p.showLists(p.modes.Selected() == settingsModeList)
	p.filter(p.query)
}

// paneFor returns a tab's pane, creating its list and sidebar on first use.
func (p *prefsWindow) paneFor(level settings.Level) *settingsPane {
	if pn := p.panes[level]; pn != nil {
		return pn
	}

	pn := &settingsPane{rows: map[string]*settingRow{}, headers: map[string]objc.ID{}}
	pn.sections = settings.Sections(level)

	if level == settings.LevelUser {
		pn.sections = append([]string{sectionThisMac}, pn.sections...)
	}

	pn.list = appkit.NewViewList(func() int { return len(pn.items) }, func(i int) objc.ID {
		if i < 0 || i >= len(pn.items) {
			return objc.Nil
		}

		return p.itemCell(pn, pn.items[i])
	})
	appkit.SetIdentifier(pn.list.Scroll, "settings-list")
	objc.Msg(pn.list.Scroll, "setContentInsets:", objc.EdgeInsets{Top: 4, Bottom: 24})

	pn.side = appkit.LeadingStack(2)

	for _, title := range pn.sections {
		link := appkit.LinkButton(func() { p.scrollTo(title) })
		objc.Msg(link, "setTitle:", objc.String(title))
		objc.Msg(link, "setAlignment:", appkit.TextAlignmentLeft)
		appkit.SetIdentifier(link, "settings-section-"+title)
		appkit.UseAutoLayout(link)

		pill := appkit.NewTintBox(settingsPillRadius)
		box := objc.Msg(pill.View, "contentView")
		objc.Msg(box, "addSubview:", link)
		objc.Msg(pn.side, "addArrangedSubview:", pill.View)
		objc.Release(pill.View) // the stack keeps it

		c := appkit.Anchor
		appkit.Activate(
			appkit.Equal(c(link, "leadingAnchor"), c(box, "leadingAnchor"), settingsPillPad),
			appkit.Equal(c(link, "trailingAnchor"), c(box, "trailingAnchor"), -settingsPillPad),
			appkit.Equal(c(link, "topAnchor"), c(box, "topAnchor"), settingsPillPadY),
			appkit.Equal(c(link, "bottomAnchor"), c(box, "bottomAnchor"), -settingsPillPadY),
			appkit.Equal(c(pill.View, "widthAnchor"), c(pn.side, "widthAnchor"), 0),
		)

		pn.links = append(pn.links, link)
		pn.pills = append(pn.pills, pill)
	}

	pn.list.OnScroll(func() { p.markSection(pn) })

	for _, v := range []objc.ID{pn.side, pn.list.Scroll} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.content, "addSubview:", v)
	}

	c := appkit.Anchor
	appkit.Activate(
		appkit.Equal(c(pn.side, "topAnchor"), c(p.header, "bottomAnchor"), 14),
		appkit.Equal(c(pn.side, "leadingAnchor"), c(p.content, "leadingAnchor"), settingsInset-settingsPillPad),
		appkit.EqualConst(c(pn.side, "widthAnchor"), settingsSidebar+settingsPillPad),

		appkit.Equal(c(pn.list.Scroll, "topAnchor"), c(p.header, "bottomAnchor"), 10),
		appkit.Equal(c(pn.list.Scroll, "leadingAnchor"), c(pn.side, "trailingAnchor"), 12),
		appkit.Equal(c(pn.list.Scroll, "trailingAnchor"), c(p.content, "trailingAnchor"), 0),
		appkit.Equal(c(pn.list.Scroll, "bottomAnchor"), c(p.content, "bottomAnchor"), 0),
	)

	p.panes[level] = pn

	return pn
}

// itemCell returns the list cell of an item, making it on first use (main
// thread, inside the table's callback: it builds views only).
func (p *prefsWindow) itemCell(pn *settingsPane, it paneItem) objc.ID {
	switch {
	case it.mac:
		if p.macCell == objc.Nil {
			p.macCell = objc.Retain(appkit.ListCell(p.mac, 0))
		}

		return p.macCell
	case it.agents:
		if p.agentsCell == objc.Nil {
			p.agentsCell = objc.Retain(appkit.ListCell(p.agents, 0))
		}

		return p.agentsCell
	case it.header != "":
		h, ok := pn.headers[it.header]
		if !ok {
			label := appkit.BoldLabel(it.header, 15)
			appkit.SetIdentifier(label, "settings-header-"+it.header)
			h = objc.Retain(appkit.ListCell(label, 0))
			pn.headers[it.header] = h
		}

		return h
	default:
		if row := p.rowFor(pn, it.path); row != nil {
			return row.cell
		}

		return objc.Nil
	}
}

// rowFor returns a setting's row views in a pane, making them on first use
// with the current view's values.
func (p *prefsWindow) rowFor(pn *settingsPane, path string) *settingRow {
	if row, ok := pn.rows[path]; ok {
		return row
	}

	if p.view == nil {
		return nil
	}

	for _, r := range p.view.Rows {
		if r.Path == path {
			row := p.newRow(r)
			row.cell = objc.Retain(appkit.ListCell(row.view, 0))
			pn.rows[path] = row

			return row
		}
	}

	return nil
}

// showLists shows the current pane and the search row (the list view), or
// hides every pane (the TOML view).
func (p *prefsWindow) showLists(on bool) {
	for _, pn := range p.panes {
		if pn != nil {
			shown := on && pn == p.pane
			appkit.SetHidden(pn.list.Scroll, !shown)
			appkit.SetHidden(pn.side, !shown)
		}
	}

	appkit.SetHidden(objc.Msg(p.search, "superview"), !on)
	appkit.SetHidden(p.webHost, on)
}

// refill shows the current view's values in the rows made so far; rows
// made later read them when they are made.
func (p *prefsWindow) refill() {
	byPath := map[string]settings.Row{}
	for _, r := range p.view.Rows {
		byPath[r.Path] = r
	}

	// Rows whose height changes with their content: the labels row grows
	// with its lines, and a row loses its error line here. The table no
	// longer reloads after a write, so those rows are re-measured by path.
	resized := []string{"labels"}

	for path, row := range p.pane.rows {
		if r, ok := byPath[path]; ok {
			p.fill(row, r)
		}

		if row.errShown {
			row.errShown = false
			appkit.SetHidden(row.error, true)
			resized = append(resized, path)
		}
	}

	for _, path := range resized {
		p.pane.refreshItem(func(it paneItem) bool { return it.path == path })
	}
}

// newRow builds the views of one setting: a title with its marker and a
// reset link, a description, and the control.
func (p *prefsWindow) newRow(r settings.Row) *settingRow {
	row := &settingRow{setting: r.Setting}

	title := appkit.BoldLabel(r.Title, 13)
	objc.Msg(title, "setToolTip:", objc.String(r.Path))
	row.marker = appkit.SecondaryLabel("")
	row.reset = appkit.LinkButton(func() { p.reset(row.setting.Path) })
	objc.Msg(row.reset, "setTitle:", objc.String("Reset"))
	appkit.SetIdentifier(row.reset, "settings-reset-"+r.Path)

	titleRow := appkit.HStack(8, title, row.marker, row.reset)

	short, long := settings.Excerpt(r.Description, descriptionLimit)
	desc := appkit.WrappingLabel(short, 0)
	objc.Msg(desc, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	row.desc, row.full = desc, r.Description

	block := desc
	if long {
		row.more = appkit.LinkButton(func() { p.toggleDescription(row) })
		objc.Msg(row.more, "setTitle:", objc.String("Show more"))
		appkit.SetIdentifier(row.more, "settings-more-"+r.Path)
		block = appkit.LeadingStack(6, desc, row.more)
	}

	row.error = appkit.WrappingLabel("", 0)
	objc.Msg(row.error, "setTextColor:", appkit.SystemColor("systemRedColor"))
	appkit.SetHidden(row.error, true)

	row.control = p.newControl(row)
	row.stepper = p.newStepper(row)

	control := row.control
	if row.stepper != objc.Nil {
		control = appkit.HStack(4, row.control, row.stepper)
	}

	parts := []objc.ID{titleRow}

	switch {
	case r.Kind == bqconfig.KindBool && row.control != objc.Nil:
		// A check box beside its description, as VS Code draws it. Where the
		// file cannot change it, fill shows the state as text instead.
		box := []objc.ID{row.control}
		if r.Editable() {
			row.state = appkit.BoldLabel("", 13)
			appkit.SetIdentifier(row.state, "settings-state-"+r.Path)
			box = append(box, row.state)
		}

		parts = append(parts, appkit.HStack(6, append(box, block)...))
	case row.control != objc.Nil:
		parts = append(parts, block, control)
	default:
		parts = append(parts, block)
	}

	if r.Path == "labels" {
		row.labels = appkit.LeadingStack(6)
		appkit.SetIdentifier(row.labels, "settings-labels")
		parts = append(parts, row.labels)
	}

	parts = append(parts, row.error)

	if r.Path == copyProblemPath {
		row.problem = appkit.WrappingLabel("", 0)
		objc.Msg(row.problem, "setTextColor:", appkit.SystemColor("systemRedColor"))
		appkit.SetIdentifier(row.problem, "settings-problem-"+r.Path)
		setProblem(row.problem, app.CopyErrorText(p.s.catalogStatus()))
		parts = append(parts, row.problem)
	}

	row.view = appkit.LeadingStack(4, parts...)
	appkit.SetIdentifier(row.view, "settings-row-"+r.Path)

	// Everything below the title stays within the row, so long text wraps.
	for _, v := range parts[1:] {
		appkit.UseAutoLayout(v)
		appkit.Activate(appkit.LessOrEqual(appkit.Anchor(v, "widthAnchor"), appkit.Anchor(row.view, "widthAnchor"), 0))
	}

	appkit.UseAutoLayout(desc)
	appkit.Activate(appkit.LessOrEqual(appkit.Anchor(desc, "widthAnchor"), appkit.Anchor(row.view, "widthAnchor"), -28))

	p.fill(row, r)

	return row
}

// newControl makes the control for a setting's kind, or a link to the
// TOML view for the kinds without one.
// toggleDescription shows a long description in full, or cut to its excerpt,
// and re-measures the row, whose height follows the text.
func (p *prefsWindow) toggleDescription(row *settingRow) {
	row.expanded = !row.expanded

	text, title := row.full, "Show less"
	if !row.expanded {
		text, _ = settings.Excerpt(row.full, descriptionLimit)
		title = "Show more"
	}

	appkit.SetString(row.desc, text)
	objc.Msg(row.more, "setTitle:", objc.String(title))

	path := row.setting.Path
	p.pane.refreshItem(func(it paneItem) bool { return it.path == path })
}

func (p *prefsWindow) newControl(row *settingRow) objc.ID {
	s := row.setting
	path := s.Path

	var c objc.ID

	switch {
	case path == "labels":
		return objc.Nil
	case !s.Editable():
		c = appkit.LinkButton(func() { p.editInTOML(path) })
		objc.Msg(c, "setTitle:", objc.String("Edit in TOML…"))
	case s.Kind == bqconfig.KindBool:
		c = appkit.RevealCheckbox("", false, func(on bool) { p.commit(path, on) })
	case s.Kind == bqconfig.KindEnum || s.Kind == bqconfig.KindBoolOrEnum:
		row.enum = s.Enum
		c = appkit.RevealPopUp(enumTitles(s, s.Enum), -1, func(i int) {
			e := row.enum
			if i < 0 || i >= len(e) {
				return
			}

			// An empty default (a font family's) is chosen by removing
			// the key, not by writing "".
			if e[i] == "" && row.setting.Default == "" {
				p.reset(path)

				return
			}

			p.commit(path, enumValue(row.setting, e[i]))
		})
	default:
		c = appkit.RevealTextField("", settingsField)
		objc.Msg(c, "setTarget:", objc.TargetFor(c, func(sender objc.ID) { p.commitText(row, appkit.StringValue(sender)) }))
		objc.Msg(c, "setAction:", objc.Sel(objc.ActionSelector))
	}

	appkit.SetIdentifier(c, "settings-control-"+path)

	return c
}

// stepperMaxRange is the widest range of a whole-number setting that gets
// a stepper beside its field, as macOS pairs one with a small number (the
// font size, 9 to 24); a wide range is typed.
const stepperMaxRange = 100

// newStepper makes the stepper of a whole-number setting with a small
// range, or returns nil.
func (p *prefsWindow) newStepper(row *settingRow) objc.ID {
	s := row.setting
	if s.Kind != bqconfig.KindInt || !s.Editable() || s.Min == nil || s.Max == nil || *s.Max-*s.Min > stepperMaxRange {
		return objc.Nil
	}

	st := objc.Msg(objc.New("NSStepper"), "autorelease") // the row's stack keeps it
	objc.Msg(st, "setMinValue:", *s.Min)
	objc.Msg(st, "setMaxValue:", *s.Max)
	objc.Msg(st, "setIncrement:", 1.0)
	objc.Msg(st, "setValueWraps:", false)
	objc.Msg(st, "setTarget:", objc.TargetFor(st, func(sender objc.ID) {
		p.commitText(row, strconv.FormatInt(objc.Send[int64](sender, "integerValue"), 10))
	}))
	objc.Msg(st, "setAction:", objc.Sel(objc.ActionSelector))
	appkit.SetIdentifier(st, "settings-stepper-"+s.Path)

	return st
}

// enumTitles are the popup titles of s's values.
func enumTitles(s settings.Setting, values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = s.EnumTitle(v)
	}

	return out
}

// enumValue spells an enum choice as the file does: true and false of a
// bool-or-enum key are TOML booleans.
func enumValue(s settings.Setting, v string) any {
	if s.Kind == bqconfig.KindBoolOrEnum && (v == "true" || v == "false") {
		return v == "true"
	}

	return v
}

// fill shows a row's values: the control holds the value in effect, the
// marker says where it comes from.
func (p *prefsWindow) fill(row *settingRow, r settings.Row) {
	row.setting = r.Setting
	appkit.SetString(row.marker, r.Note)
	appkit.SetHidden(row.reset, !r.Set || p.readOnly())

	color := "secondaryLabelColor"
	if r.Marker == settings.MarkOverridden || r.Marker == settings.MarkStricter {
		color = "systemOrangeColor"
	}

	objc.Msg(row.marker, "setTextColor:", appkit.SystemColor(color))

	shown := r.Effective
	if r.Set {
		shown = r.Value
	}

	c := row.control

	switch {
	case c == objc.Nil:
	case !r.Editable():
	case r.Kind == bqconfig.KindBool:
		on, _ := shown.(bool)
		appkit.SetChecked(c, on)
	case r.Kind == bqconfig.KindEnum || r.Kind == bqconfig.KindBoolOrEnum:
		if !slices.Equal(row.enum, r.Enum) {
			row.enum = slices.Clone(r.Enum)
			appkit.SetPopUpItems(c, enumTitles(r.Setting, row.enum), -1)
		}

		appkit.SelectPopUp(c, slices.Index(row.enum, fmt.Sprint(shown)))
	default:
		text := ""
		if r.Set {
			text = formatValue(r.Value)
		}

		appkit.SetString(c, text)
		objc.Msg(c, "setPlaceholderString:", objc.String(formatValue(r.Effective)))
	}

	if c != objc.Nil && r.Editable() {
		objc.Msg(c, "setEnabled:", !p.readOnly())
	}

	if row.stepper != objc.Nil {
		if v, err := strconv.ParseFloat(formatValue(shown), 64); err == nil {
			objc.Msg(row.stepper, "setDoubleValue:", v)
		}

		objc.Msg(row.stepper, "setEnabled:", r.Editable() && !p.readOnly())
	}

	if row.state != objc.Nil {
		// Read-only, the value is text: a disabled box looks like a box that
		// is off, whatever its value.
		frozen := p.readOnly()
		appkit.SetHidden(c, frozen)
		appkit.SetHidden(row.state, !frozen)
		appkit.SetString(row.state, onOff(shown))
	}

	if row.labels != objc.Nil {
		p.fillLabels(row, r.Labels)
	}
}

func (p *prefsWindow) readOnly() bool { return p.view == nil || p.view.ReadOnly != "" }

// fillLabels shows the labels in effect: one line per label with its value
// in a field (editing it sets the label in this tab's file), where it comes
// from, and Remove for the labels this file sets; then a line to add one.
// At most settings.MaxLabels lines exist, the most BigQuery accepts.
func (p *prefsWindow) fillLabels(row *settingRow, labels []settings.Label) {
	editable := !p.readOnly()
	if row.labelsMade && row.labelsEditable == editable && slices.Equal(row.labelsShown, labels) {
		return
	}

	row.labelsMade = true
	row.labelsEditable = editable
	row.labelsShown = slices.Clone(labels)

	for _, t := range row.labelTargets {
		objc.Release(t) // the registry forgets it when it is destroyed
	}

	row.labelTargets = row.labelTargets[:0]

	for _, v := range objc.ArrayItems(objc.Msg(row.labels, "arrangedSubviews")) {
		objc.Msg(row.labels, "removeArrangedSubview:", v)
		objc.Msg(v, "removeFromSuperview")
	}

	target := func(fn func(sender objc.ID)) objc.ID {
		t := objc.NewTarget(fn)
		row.labelTargets = append(row.labelTargets, t)

		return t
	}
	for _, l := range labels {
		key := appkit.Label(l.Key, 0)
		objc.Msg(key, "setFont:", objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", appkit.UISize(settingsKeySize), 0.0))
		appkit.UseAutoLayout(key)
		appkit.Activate(appkit.EqualConst(appkit.Anchor(key, "widthAnchor"), 150))

		value := appkit.RevealTextField("", 200)
		appkit.SetString(value, l.Value)
		appkit.SetIdentifier(value, "settings-label-"+l.Key)
		objc.Msg(value, "setEnabled:", editable)

		path, was := "labels."+l.Key, l.Value
		objc.Msg(value, "setTarget:", target(func(sender objc.ID) {
			if v := strings.TrimSpace(appkit.StringValue(sender)); v != was {
				p.commit(path, v)
			}
		}))
		objc.Msg(value, "setAction:", objc.Sel(objc.ActionSelector))

		views := []objc.ID{key, value, appkit.SecondaryLabel(l.Note)}

		if l.SetHere && editable {
			remove := objc.Msg(objc.Cls("NSButton"), "buttonWithTitle:target:action:", objc.String("Remove"),
				target(func(objc.ID) { p.reset(path) }), objc.Sel(objc.ActionSelector))
			appkit.FitUIFont(remove)
			appkit.SetIdentifier(remove, "settings-label-remove-"+l.Key)
			views = append(views, remove)
		}

		objc.Msg(row.labels, "addArrangedSubview:", appkit.HStack(8, views...))
	}

	newKey := appkit.RevealTextField("key", 150)
	newValue := appkit.RevealTextField("value", 200)
	appkit.SetIdentifier(newKey, "settings-label-new-key")
	appkit.SetIdentifier(newValue, "settings-label-new-value")

	add := objc.Msg(objc.Cls("NSButton"), "buttonWithTitle:target:action:", objc.String("Add Label"),
		target(func(objc.ID) {
			if k := strings.TrimSpace(appkit.StringValue(newKey)); k != "" {
				p.commit("labels."+k, strings.TrimSpace(appkit.StringValue(newValue)))
			}
		}), objc.Sel(objc.ActionSelector))
	appkit.FitUIFont(add)
	appkit.SetIdentifier(add, "settings-label-add")

	full := len(labels) >= settings.MaxLabels
	for _, c := range []objc.ID{newKey, newValue, add} {
		objc.Msg(c, "setEnabled:", editable && !full)
	}

	if full {
		objc.Msg(add, "setToolTip:", objc.String(fmt.Sprintf("A job takes at most %d labels.", settings.MaxLabels)))
	}

	count := appkit.SecondaryLabel(fmt.Sprintf("%d of %d labels", len(labels), settings.MaxLabels))
	objc.Msg(row.labels, "addArrangedSubview:", appkit.HStack(8, newKey, newValue, add, count))
}

// onOff names a check box's value.
func onOff(v any) string {
	if on, _ := v.(bool); on {
		return "On"
	}

	return "Off"
}

func formatValue(v any) string {
	switch l := v.(type) {
	case nil:
		return ""
	case []any:
		parts := make([]string, len(l))
		for i, x := range l {
			parts[i] = fmt.Sprint(x)
		}

		return strings.Join(parts, ", ")
	case []string:
		return strings.Join(l, ", ")
	case []int64:
		parts := make([]string, len(l))
		for i, x := range l {
			parts[i] = strconv.FormatInt(x, 10)
		}

		return strings.Join(parts, ", ")
	default:
		return fmt.Sprint(v)
	}
}

// parseValue reads a text field as the setting's kind; an empty field
// removes the key.
func parseValue(s settings.Setting, text string) (value any, remove bool, err error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, true, nil
	}

	split := func() []string {
		var out []string

		for part := range strings.SplitSeq(text, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}

		return out
	}

	switch s.Kind {
	case bqconfig.KindInt:
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, false, fmt.Errorf("use a whole number, not %q", text)
		}

		return n, false, nil
	case bqconfig.KindFloat:
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, false, fmt.Errorf("use a number such as 6.25, not %q", text)
		}

		return f, false, nil
	case settings.KindIntList:
		var out []int64

		for _, part := range split() {
			n, err := strconv.ParseInt(part, 10, 64)
			if err != nil {
				return nil, false, fmt.Errorf("use whole numbers separated by commas, not %q", part)
			}

			out = append(out, n)
		}

		return out, false, nil
	case bqconfig.KindStringList, bqconfig.KindRuleSelectors, bqconfig.KindGlobs:
		return split(), false, nil
	default:
		return text, false, nil
	}
}

func (p *prefsWindow) commitText(row *settingRow, text string) {
	if row.setting.Path == "" || p.view == nil {
		return
	}

	for _, r := range p.view.Rows {
		if r.Path == row.setting.Path && r.Set && formatValue(r.Value) == strings.TrimSpace(text) {
			return // unchanged
		}
	}

	value, remove, err := parseValue(row.setting, text)

	switch {
	case err != nil:
		p.showRowError(row.setting.Path, err)
	case remove:
		p.reset(row.setting.Path)
	default:
		p.commit(row.setting.Path, value)
	}
}

// commit writes one key and applies it.
func (p *prefsWindow) commit(path string, value any) {
	if p.view == nil {
		return
	}

	_, err := settings.Set(p.view, path, value)
	p.afterWrite(path, "Saved", err)
}

func (p *prefsWindow) reset(path string) {
	if p.view == nil {
		return
	}

	_, err := settings.Reset(p.view, path)
	p.afterWrite(path, "Reset", err)
}

// afterWrite reloads the tab and applies the change live, or shows why the
// write was refused.
func (p *prefsWindow) afterWrite(path, verb string, err error) {
	switch {
	case errors.Is(err, settings.ErrChangedOnDisk):
		p.reload()
		p.banner.ShowNote("The file changed on disk", "Another program wrote it, so it was reloaded. Make the change again.", "")

		return
	case err != nil:
		p.showRowError(path, err)

		return
	}

	p.reload()
	p.flash(fmt.Sprintf("✓ %s %s in %s", verb, path, p.tabName()))
	p.s.ApplyUserSettings()
}

// flash shows, after the search field, what the last write did. Switching
// tabs clears it.
func (p *prefsWindow) flash(text string) {
	appkit.SetString(p.status, text)
	appkit.SetHidden(p.status, text == "")
}

// tabName names the tab's file, for the status line.
func (p *prefsWindow) tabName() string {
	if p.view == nil {
		return ""
	}

	return p.view.Tab.Name()
}

// copyProblemPath is the setting whose row shows the catalog's last
// failure to read it.
const copyProblemPath = "ui.catalog.information_schema_partitions_table"

// setProblem shows text in a row's problem label, hidden when empty.
func setProblem(label objc.ID, text string) {
	appkit.SetString(label, text)
	appkit.SetHidden(label, text == "")
}

// syncCopyProblem shows text, the PARTITIONS copy's last failure ("" for
// none), under the copy setting in every pane that built its row.
func (p *prefsWindow) syncCopyProblem(text string) {
	for _, pn := range p.panes {
		if pn == nil {
			continue
		}

		row, ok := pn.rows[copyProblemPath]
		if !ok || row.problem == objc.Nil {
			continue
		}

		if objc.GoString(objc.Msg(row.problem, "stringValue")) == text {
			continue
		}

		setProblem(row.problem, text)
		pn.refreshItem(func(it paneItem) bool { return it.path == copyProblemPath })
	}
}

func (p *prefsWindow) showRowError(path string, err error) {
	if label, ok := strings.CutPrefix(path, "labels."); ok && label != "" {
		path = "labels"
	}

	if row := p.rowFor(p.pane, path); row != nil {
		appkit.SetString(row.error, "✕ "+err.Error())
		appkit.SetHidden(row.error, false)
		row.errShown = true
		p.pane.refreshItem(func(it paneItem) bool { return it.path == path })

		return
	}

	p.showBanner("Could not save the setting", err.Error(), "")
}

// refreshFontPickers gives the font pickers the latest family lists,
// leaving every other row alone: a scan can end while the user types in a
// field, and refilling that field would replace the text and its undo.
func (p *prefsWindow) refreshFontPickers() {
	if p.view == nil || p.pane == nil {
		return
	}

	for i := range p.view.Rows {
		r := &p.view.Rows[i]

		choices, ok := r.FontChoices(r.Value)
		if !ok {
			continue
		}

		r.Enum = choices
		if row := p.pane.rows[r.Path]; row != nil {
			p.fill(row, *r)
		}
	}
}

// reload rereads the tab's file and refreshes the rows in place.
func (p *prefsWindow) reload() {
	if p.view == nil {
		return
	}

	env, tab := p.env(p.view.Tab.Level)
	p.view = settings.Load(env, tab)
	p.refill()

	p.showViewBanner()
	p.filter(p.query)
}

// filter lists the rows that match the search under their section
// headers; a section without a match is left out.
func (p *prefsWindow) filter(query string) {
	p.query = query

	pn := p.pane
	if pn == nil {
		return
	}

	var rows []settings.Row
	if p.view != nil {
		rows = settings.Filter(p.view.Rows, query)
	}

	// A search starts from the top and clearing it returns to where the
	// list was. Writes leave the search state alone.
	searching := strings.TrimSpace(query) != ""
	if searching && !pn.searching {
		pn.searchOffset = pn.list.Offset()
	}

	// Reload only when the list of entries changed. A write leaves the
	// entries alone and refills the rows in place; reloading the table then
	// re-measures every row under the pointer and loses the click that
	// caused the write.
	if items := paneItems(pn.sections, rows, query); !slices.Equal(items, pn.items) {
		pn.items = items
		pn.list.Reload()

		if searching {
			pn.list.ScrollTo(0)
		}
	}

	if !searching && pn.searching {
		pn.list.ScrollTo(pn.searchOffset)
	}

	pn.searching = searching
	p.markSection(pn)

	set := 0

	if p.view != nil {
		for _, r := range p.view.Rows {
			if r.Set {
				set++
			}
		}
	}

	appkit.SetString(p.count, fmt.Sprintf("%d set in this file", set))
}

// paneItems lists sections with their matching rows under a header; a
// section without a match is left out. This Mac matches its own words.
func paneItems(sections []string, rows []settings.Row, query string) []paneItem {
	q := strings.ToLower(strings.TrimSpace(query))

	var items []paneItem

	for _, title := range sections {
		var section []paneItem

		if title == sectionThisMac {
			if q == "" || strings.Contains(strings.ToLower(sectionThisMac+" location dataset"), q) {
				section = append(section, paneItem{mac: true})
			}
		}

		for _, r := range rows {
			if settings.SectionTitle(r.Section()) == title {
				section = append(section, paneItem{path: r.Path})
			}
		}

		if title == sectionCompose && (q == "" || strings.Contains(agentsWords, q)) {
			section = append(section, paneItem{agents: true})
		}

		if len(section) > 0 {
			items = append(items, paneItem{header: title})
			items = append(items, section...)
		}
	}

	return items
}

// markSection emphasizes the sidebar link of the section the list shows.
func (p *prefsWindow) markSection(pn *settingsPane) {
	// A jump to a section emphasizes that section (see scrollTo); the
	// scroll it makes is not a reason to change the emphasis.
	if pn.jumping {
		return
	}

	p.emphasize(pn, pn.sectionAtTop())
}

// emphasize fills the pill of cur's sidebar link and empties the others.
func (p *prefsWindow) emphasize(pn *settingsPane, cur string) {
	if cur == pn.current {
		return
	}

	pn.current = cur

	for i, title := range pn.sections {
		if i < len(pn.pills) {
			fill := 0.0
			if title == cur {
				fill = settingsPillFill
			}

			pn.pills[i].SetColors(appkit.SystemColor("controlAccentColor"), false, fill)
		}
	}
}

// sectionAtTop is the section whose header is at the top of the list: the
// last header at or above the top edge, or the first header when the list
// starts above them all. At the end of the list it is the last section, since
// a short last section cannot be scrolled to the top.
func (pn *settingsPane) sectionAtTop() string {
	visible := pn.list.Visible()
	atEnd := visible.Origin.Y+visible.Size.Height >= pn.list.DocumentHeight()-2

	cur, last := "", ""

	for i, it := range pn.items {
		if it.header == "" {
			continue
		}

		last = it.header
		if cur == "" || pn.list.RowTop(i) <= visible.Origin.Y+1 {
			cur = it.header
		}
	}

	if atEnd && last != "" {
		return last
	}

	return cur
}

// scrollTo jumps to a section from its sidebar link, which then stays
// emphasized: a short last section cannot be scrolled to the top, so the
// list alone would not say which link was chosen.
func (p *prefsWindow) scrollTo(section string) {
	pn := p.pane

	for i, it := range pn.items {
		if it.header == section {
			pn.jumping = true
			pn.list.ScrollToRow(i)
			pn.jumping = false
			p.emphasize(pn, section)

			return
		}
	}
}

// editInTOML switches to the TOML view with the cursor on a key.
func (p *prefsWindow) editInTOML(path string) {
	line := 0
	if p.view != nil {
		line = tomledit.Locate(p.view.Text, strings.Split(path, "."))
	}

	p.modes.Select(settingsModeTOML)
	p.showTOML(line)
}

func (p *prefsWindow) selectMode(mode int) {
	if mode == settingsModeList {
		if !p.resolveDirty(func() {
			p.modes.Select(settingsModeList)
			p.selectMode(settingsModeList)
		}) {
			p.modes.Select(settingsModeTOML)

			return
		}

		p.showLists(true)
		p.reload()

		return
	}

	p.showTOML(0)
}

// showTOML shows the file in the TOML view, creating the view on first use.
func (p *prefsWindow) showTOML(line int) {
	if p.view == nil {
		p.modes.Select(settingsModeList)

		return
	}

	if err := p.ensureWeb(); err != nil {
		p.modes.Select(settingsModeList)
		p.showBanner("The TOML view could not start", err.Error(), "")

		return
	}

	p.showLists(false)

	p.page.SetText(string(p.view.Text), line)
	p.setTOMLReadOnly(p.view.Unwritable)
	p.page.SetMarkers(markers(p.view.Problems))
	p.page.Focus()
}

func (p *prefsWindow) setTOMLReadOnly(ro bool) {
	p.tomlReadOnly = ro
	if p.web == nil || p.page == nil || !p.page.Ready() {
		return
	}

	if ro {
		p.web.Eval("window.monaco&&monaco.editor&&monaco.editor.getEditors().forEach(function(e){e.updateOptions({readOnly:true})})")
	} else {
		p.web.Eval("window.monaco&&monaco.editor&&monaco.editor.getEditors().forEach(function(e){e.updateOptions({readOnly:false})})")
	}
}

func markers(problems []bqconfig.Problem) []editor.Marker {
	out := make([]editor.Marker, 0, len(problems))
	for _, pr := range problems {
		out = append(out, editor.Marker{Line: pr.Line, Column: pr.Column, Message: pr.Message, Warning: pr.Warning})
	}

	return out
}

func (p *prefsWindow) ensureWeb() error {
	if p.web != nil {
		return nil
	}

	page := &editor.SettingsPage{}

	web, err := webkit.New(webkit.Options{
		Scheme:      editorScheme,
		Serve:       serveEditorAsset,
		MessageName: editor.SettingsMessageName,
		OnMessage:   page.Receive,
		Inspectable: p.s.opts.Inspectable,
		Ephemeral:   true,
		Navigate:    allowEditorNavigation,
	})
	if err != nil {
		return err
	}

	page.Eval = web.Eval
	page.OnReady = func() {
		p.setTOMLReadOnly(p.tomlReadOnly)
	}
	page.OnDirty = func(d bool) {
		p.dirty = d
		objc.Msg(p.window, "setDocumentEdited:", d)
	}
	page.OnSave = p.saveText
	page.OnCheck = func(text string) {
		if p.view != nil && len(text) <= bqconfig.MaxFileBytes {
			page.SetMarkers(markers(bqconfig.CheckFile(p.view.Tab.Path, []byte(text))))
		}
	}

	p.web, p.page = web, page
	appkit.AddFilling(p.webHost, web.View, 0)
	web.Load(editor.SettingsURL)

	if p.s.Theme != nil {
		page.SetTheme(themePayload(p.s.Theme))
	}

	return nil
}

// saveText saves the TOML view's buffer.
func (p *prefsWindow) saveText(text string, version int) {
	if p.view == nil {
		return
	}

	_, err := settings.SaveText(p.view, []byte(text))

	var perr *settings.ProblemsError

	switch {
	case errors.As(err, &perr):
		p.page.SetMarkers(markers(perr.Problems))
		p.showBanner("Not saved", err.Error(), "Fix the marked line and save again (⌘S).")
	case errors.Is(err, settings.ErrChangedOnDisk):
		p.showChangedOnDisk()
	case err != nil:
		p.showBanner("Not saved", err.Error(), "")
	default:
		p.page.Saved(version)
		p.dirty = false
		objc.Msg(p.window, "setDocumentEdited:", false)
		p.reload()
		p.page.SetMarkers(markers(p.view.Problems))
		p.s.ApplyUserSettings()

		if then := p.afterSave; then != nil {
			p.afterSave = nil
			then()
		}

		return
	}

	p.afterSave = nil // a refused save keeps the window as it is
}

// refreshFromDisk picks up an edit made in another program when bqui
// comes to the front: a clean TOML view or the list reloads; a dirty
// buffer keeps the user's edits and says the file changed.
func (p *prefsWindow) refreshFromDisk() {
	if p.view == nil || !objc.Send[bool](p.window, "isVisible") {
		return
	}

	env, tab := p.env(p.view.Tab.Level)
	fresh := settings.Load(env, tab)

	if fresh.Stamp == p.view.Stamp {
		return
	}

	if p.dirty {
		p.showChangedOnDisk()

		return
	}

	p.reload()

	if p.web != nil && p.modes.Selected() == settingsModeTOML {
		p.page.SetText(string(p.view.Text), 0)
		p.setTOMLReadOnly(p.view.Unwritable)
		p.page.SetMarkers(markers(p.view.Problems))
	}
}

// showChangedOnDisk offers the ways out when another program wrote the
// file under unsaved TOML edits.
func (p *prefsWindow) showChangedOnDisk() {
	p.banner.ShowNoteLinks("The file changed on disk", []appkit.BannerLink{
		{Label: "Reload", Text: "Discard your edits and show the file as it is now.", Run: p.reloadTOML},
		{Label: "Overwrite", Text: "Save your edits over the other program's.", Run: p.overwriteTOML},
		{Label: "Keep editing", Text: "Saving stays refused until you reload or overwrite.", Run: p.banner.Hide},
	}, "")
}

// reloadTOML drops the TOML edits and shows the file as it is on disk.
func (p *prefsWindow) reloadTOML() {
	p.dirty = false
	objc.Msg(p.window, "setDocumentEdited:", false)
	p.reload()

	if p.page != nil {
		p.page.SetText(string(p.view.Text), 0)
		if p.modes.Selected() == settingsModeTOML {
			p.setTOMLReadOnly(p.view.Unwritable)
		}
		p.page.SetMarkers(markers(p.view.Problems))
	}
}

// overwriteTOML saves the TOML edits over the file as it is now.
func (p *prefsWindow) overwriteTOML() {
	if p.view == nil || p.page == nil {
		return
	}

	env, tab := p.env(p.view.Tab.Level)
	p.view = settings.Load(env, tab)
	p.page.Save()
}

// resolveDirty asks what to do with unsaved TOML edits before an action;
// true lets the action go on now. Save returns false: the page sends its
// text, and then runs after a successful save, so a refused save keeps the
// edits on screen. Cancel returns false.
func (p *prefsWindow) resolveDirty(then func()) bool {
	if !p.dirty || p.page == nil {
		return true
	}

	switch p.confirm("Save the changes to the settings file?", "Your edits in the TOML view are not saved.",
		"Save", "Discard", "Cancel") {
	case alertFirst:
		p.afterSave = then
		p.page.Save() // the page answers through OnSave

		return false
	case alertSecond:
		p.dirty = false
		objc.Msg(p.window, "setDocumentEdited:", false)

		return true
	default:
		return false
	}
}

func (p *prefsWindow) keyEquivalent(ev appkit.KeyEvent) bool {
	if ev.Flags&appkit.ModCommand == 0 {
		return false
	}

	switch ev.Chars {
	case "s":
		if p.page != nil && p.modes.Selected() == settingsModeTOML {
			p.page.Save()

			return true
		}
	case "f":
		if p.modes.Selected() == settingsModeList {
			objc.Msg(p.window, "makeFirstResponder:", p.search)

			return true
		}
	case "w":
		objc.Msg(p.window, "performClose:", objc.Nil)

		return true
	}

	return false
}

func (p *prefsWindow) shouldClose() bool {
	return p.resolveDirty(func() { objc.Msg(p.window, "performClose:", objc.Nil) })
}

// closed releases the TOML view, every retained pane cell and target, and the
// Settings window itself so closing Settings reclaims its AppKit view tree.
func (p *prefsWindow) closed() {
	if p.web != nil {
		p.web.Close()
		p.web, p.page, p.dirty, p.afterSave = nil, nil, false, nil
	}

	if p.s.prefs == p {
		p.s.prefs = nil
	}

	win := p.window
	p.window = objc.Nil
	p.view = nil
	p.pane = nil

	retained := p.takeRetained()

	objc.Main(func() { // app-wide: after the window
		if win != objc.Nil {
			appkit.DetachContent(win)
		}

		for _, id := range retained {
			objc.Release(id)
		}

		if win != objc.Nil {
			objc.Release(win)
		}
	})
}

// takeRetained gathers every ObjC object retained by p and clears the fields
// holding them so teardown is idempotent.
func (p *prefsWindow) takeRetained() []objc.ID {
	var out []objc.ID

	for _, id := range []*objc.ID{&p.mac, &p.macCell, &p.agents, &p.agentsCell} {
		if *id != objc.Nil {
			out = append(out, *id)
			*id = objc.Nil
		}
	}

	for i, pn := range p.panes {
		if pn != nil {
			out = append(out, takePaneRetained(pn)...)
			p.panes[i] = nil
		}
	}

	return out
}

func takePaneRetained(pn *settingsPane) []objc.ID {
	var out []objc.ID

	for _, h := range pn.headers {
		if h != objc.Nil {
			out = append(out, h)
		}
	}

	for _, row := range pn.rows {
		if row.cell != objc.Nil {
			out = append(out, row.cell)
		}

		for _, t := range row.labelTargets {
			if t != objc.Nil {
				out = append(out, t)
			}
		}

		row.cell = objc.Nil
		row.labelTargets = nil
	}

	clear(pn.headers)
	clear(pn.rows)
	pn.items = nil

	return out
}

// setTheme follows the editor's theme in the TOML view.
func (p *prefsWindow) setTheme(payload map[string]any) {
	if p.page != nil {
		p.page.SetTheme(payload)
	}
}

func (p *prefsWindow) applyThisMac() {
	f := p.fields
	text := p.s.settings.Prefs.Text()
	text.Location, text.DefaultDataset = appkit.StringValue(f[0]), appkit.StringValue(f[1])

	if err := p.s.ApplyPreferences(text); err != nil {
		p.setMessage("✕ " + err.Error())

		return
	}

	p.setMessage("✓ Saved. Applies to the next run.")
}

// SetPreferencesMessage updates the This Mac message (smoke checks).
func (s *Shell) SetPreferencesMessage(text string) {
	if s.prefs == nil {
		return
	}

	s.prefs.setMessage(text)
}

func (p *prefsWindow) setMessage(text string) {
	appkit.SetString(p.message, text)
	appkit.SetHidden(p.message, text == "")

	if p.pane != nil {
		p.pane.refreshItem(func(it paneItem) bool { return it.mac })
	}

	mode := lineBreakWordWrap
	if needsCharWrap(text) {
		mode = lineBreakCharWrap
	}

	objc.Msg(p.message, "setLineBreakMode:", mode)
}
