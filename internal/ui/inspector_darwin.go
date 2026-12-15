//go:build darwin

package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/results"
)

const (
	inspectorInset                = 12.0
	inspectorCenteredInset        = 16.0
	charWrapTokenRunes            = 18
	lineBreakWordWrap      uint64 = 0
	inspectorTitleSize            = 14.0
	inspectorEmptySize            = 15.0 // the empty state's "No Selection"
	lineBreakCharWrap      uint64 = 1
	metadataTimeout               = 30 * time.Second
	metadataCacheTTL              = 5 * time.Minute
	metadataCacheMax              = 64 // objects the inspector keeps metadata of
	segSchema                     = 0
	segDetails                    = 1
	segPreview                    = 2
	segPartitions                 = 3

	// A row's value tree beyond inspectorHeavyNodes nodes (or holding a
	// value to truncate) is built off the main thread: a nested row of 1M
	// values took 130–210 ms. "Loading…" shows only if it is not ready
	// after inspectorLoadingDelay.
	inspectorHeavyNodes   = 20_000
	inspectorLoadingDelay = 100 * time.Millisecond
)

// inspectorHost adapts InspectorPane to its containing window: an editor
// Shell (docked) or an InspectorWindow (separate window).
type inspectorHost struct {
	app      *App
	shell    *Shell // owning Shell when docked; nil when detached
	detached bool

	post             func(func())
	notify           func(string)
	notifyError      func(string)
	fail             func(string, error)
	runner           func() *app.Runner
	jsonColors       func() map[results.JSONKind]objc.ID
	onPreviewInspect func(fields []results.Field, row []any, index int64, focus string)
	onMoreMenu       func() []appkit.MenuItem
	onPopOut         func()
	// catalog is the catalog store that types plan step columns (nil, or
	// returning nil: none).
	catalog func() *catalog.Store
}

func shellInspectorHost(s *Shell) inspectorHost {
	if s == nil {
		return inspectorHost{
			post:        orMain(nil),
			notify:      orDrop(nil),
			notifyError: orDrop(nil),
			fail:        func(string, error) {},
		}
	}

	return inspectorHost{
		app:         s.App,
		shell:       s,
		post:        s.main,
		notify:      s.notify,
		notifyError: s.notifyError,
		fail:        func(what string, err error) { s.fail(what, err) },
		runner:      func() *app.Runner { return s.Runner },
		jsonColors:  s.jsonColors,
		onPopOut:    func() { s.OpenInspectorWindow() },
		catalog:     s.catalogStore,
	}
}

// InspectorPane shows the selected object's schema and details.
type InspectorPane struct {
	View objc.ID

	be   app.Backend
	jobs app.JobsBackend
	fmt  app.Formatter

	title, subtitle, notice, status objc.ID
	empty                           objc.ID // "No Selection", centred, until something is shown
	copyButton, actions             objc.ID // actions: Query, Insert Reference, Run Again, Open Job, Refresh, Open in New Window (or Refresh and More in detached window)
	queryButton, insertBtn          objc.ID
	refreshBtn                      objc.ID   // reloads the object or job and every tab (Refresh)
	runAgainBtn, openJobBtn         objc.ID   // shown for jobs (see syncRunAgain)
	openWinBtn, moreBtn             objc.ID   // pop-out (docked) or three-dots menu (detached)
	job                             *jobAgain // the job shown, nil for other objects
	copyToActions                   objc.ID   // copy button trailing → actions leading
	copyText                        string    // what the copy button copies ("" hides it)
	seg                             *appkit.TabBar
	schema, details                 *appkit.Outline
	schemaSrc                       *schemaSource
	detailsSrc                      *detailsSource
	s                               *Shell
	host                            inspectorHost
	// stepMode is a plan stage's Names | $n switch, shown with a stage
	// (stageShown) among the actions.
	stepMode   *appkit.Segmented
	stageShown bool
	// stageReq counts Shell.ShowStage / ShowStageStep calls: a stage rendered
	// off the main thread shows only if no later one was asked for. stageNext
	// waits while the one render allowed runs (stageBusy); stageRuns counts
	// renders started (stagepanel_darwin.go). stagePlan/stageID/stageGen
	// identify the currently shown stage so picking another step of the same
	// stage focuses it in place without reloading.
	stageReq  uint64
	stageNext *stageJob
	stageBusy bool
	stageRuns int
	stagePlan *plan.Plan
	stageID   int64
	stageGen  uint64
	// typesCancel stops the running load of the tables that type the
	// shown stage's columns (nil: none runs).
	typesCancel context.CancelFunc

	gen       uint64
	rows      *rowInspector // a result row, as a tree or JSON (inspector_rows_darwin.go)
	beforeRow *app.ObjectInfo
	current   app.ObjectInfo
	table     *bigquery.Table // current table/view metadata (nil otherwise)

	schemaEmpty   objc.ID // "This table has no columns." (Schema tab, no fields)
	detailsEmpty  objc.ID // "No details to show." (Details tab, no rows)
	preview       *ResultsPane
	previewHolder objc.ID
	viewPrompt    objc.ID // prompt.stack
	prompt        *previewPrompt
	previewFor    string         // FullID whose preview is loaded or offered
	parts         *partitionsTab // the Partitions tab (inspector_partitions_darwin.go)
	wantSeg       int            // tab the user last picked (Preview and Partitions kept across objects; see leaveObject)
	// forceSegGen, if matching gen, opens the Show on forceSeg without
	// changing wantSeg (ShowPreview, ShowSchema); 0 none.
	forceSegGen uint64
	forceSeg    int

	// Column fits of the schema and details.
	schemaFit, detailsFit *columnFit

	cache *app.MetadataCache

	metaCancel   context.CancelFunc // cancels the last object metadata fetch
	layoutCancel context.CancelFunc // cancels the last wait for a view's layout
	jobCancel    context.CancelFunc // cancels the last job fetch (inspector_jobs_darwin.go)
}

func newInspectorPane(s *Shell, be app.Backend) *InspectorPane {
	return newInspectorPaneWithHost(shellInspectorHost(s), be)
}

func newInspectorPaneWithHost(host inspectorHost, be app.Backend) *InspectorPane {
	if host.post == nil {
		host.post = orMain(nil)
	}

	if host.notify == nil {
		host.notify = orDrop(nil)
	}

	if host.fail == nil {
		host.fail = func(string, error) {}
	}

	s := host.shell
	p := &InspectorPane{s: s, host: host, be: be, cache: app.NewMetadataCache(metadataCacheTTL, metadataCacheMax)}
	p.schemaSrc = &schemaSource{}
	p.detailsSrc = &detailsSource{shell: s, app: host.app, post: host.post, fail: host.fail, selVar: plan.NoVar}

	p.schema = appkit.NewOutline(p.schemaSrc, appkit.OutlineOptions{
		Columns: []appkit.Column{ // in schemaColumnIDs order
			{ID: "name", Title: "Field name", Width: 118, MinWidth: 40},
			{ID: "type", Title: "Type", Width: 62, MinWidth: 30},
			{ID: "attr", Title: "Attr", Width: 30, MinWidth: 20},
			{ID: "description", Title: "Description", Width: 126, MinWidth: 40},
		},
		Alternating:         true,
		AutomaticRowHeights: true,
		Menu:                p.schemaMenu,
		// Name and Type widths follow the rows on show.
		OnExpanded: func(uint64) { p.schemaFit.Soon() },
		OnCollapse: func(uint64) { p.schemaFit.Soon() },
		OnColumnsMoved: func() {
			if !p.host.detached {
				p.s.recordSchemaColumns(p.schema.ColumnOrder())
			}
		},
	})
	// Schema columns auto-fit their content up to schemaColumnMax and scroll
	// horizontally when wider than the pane. Extra panel width goes only to
	// Description, up to its full content width; resizing the panel leaves
	// the other columns alone.
	p.schemaFit = newColumnFit(p.schema, p.post, columnFitOptions{
		Fill:          []string{"description"},
		Min:           schemaColumnMin,
		Max:           schemaColumnMax,
		Keep:          []string{"attr"},
		Overflow:      true,
		FillToContent: true,
	})

	p.details = appkit.NewOutline(p.detailsSrc, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "key", Title: "Property", Width: 130, MinWidth: 70},
			{ID: "value", Title: "Value", Width: 160, MinWidth: 100},
		},
		Menu:                p.detailsMenu,
		OnLink:              p.onLink,
		AutomaticRowHeights: true,
		NoHorizontalScroll:  true,
		PersistentSelection: true,
		OnExpanded:          func(uint64) { p.detailsFit.Soon() },
		OnCollapse:          func(uint64) { p.detailsFit.Soon() },
	})
	p.detailsSrc.view = p.details.View
	p.detailsFit = newColumnFit(p.details, p.post, detailsFitOptions)

	p.title = appkit.WrappingLabel("", 0)
	objc.Msg(p.title, "setFont:", objc.Msg(objc.Cls("NSFont"), "boldSystemFontOfSize:", appkit.UISize(inspectorTitleSize)))
	p.subtitle = appkit.WrappingLabel("", 0)
	objc.Msg(p.subtitle, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))
	p.status = appkit.SecondaryLabel("")
	p.seg = appkit.NewTabBar([]string{"Schema", "Details", "Preview", "Partitions"}, func(i int) {
		p.wantSeg = i
		p.parts.armed = p.parts.armed || i == segPartitions
		p.showSegment(i)

		if !p.host.detached {
			p.s.recordInspectorTab(i)
		}
	})

	// The copy button and the actions form one icon group at the trailing
	// edge of the title row; the title fills the row before it and wraps
	// there. The insert arrow points left, from the inspector toward the
	// editor. Icon buttons have a fixed frame and highlight on hover, so
	// they read as clickable.
	p.copyButton = appkit.IconButton(copyIcon, copyIDTip, p.copyShown)
	// The title takes the row's spare width.
	appkit.SetHuggingPriority(p.title, 0, hugLowest)

	p.refreshBtn = appkit.IconButton(appkit.Icon{Symbol: "arrow.clockwise"}, refreshTitle, p.Refresh)

	if host.detached {
		p.moreBtn = appkit.IconButton(appkit.Icon{Symbol: "ellipsis"}, "Actions", func() {
			if p.host.onMoreMenu != nil {
				appkit.PopUpMenu(p.moreBtn, p.host.onMoreMenu())
			}
		})
		p.actions = objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(p.refreshBtn, p.moreBtn))
		p.notice = appkit.SecondaryLabel("")
		objc.Msg(p.notice, "setLineBreakMode:", lineBreakTruncatingTail)
		appkit.SetHuggingPriority(p.subtitle, 0, hugLowest)
		appkit.SetHuggingPriority(p.notice, 0, hugRequired)
		appkit.SetCompressionResistance(p.notice, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	} else {
		p.queryButton = appkit.IconButton(appkit.Icon{Symbol: "magnifyingglass"}, "Query in Current Query", p.QueryCurrent)
		appkit.SetToolTip(p.queryButton, queryButtonTip)
		p.insertBtn = appkit.IconButton(appkit.Icon{Symbol: "text.insert", Mirrored: true}, "Insert Reference", p.InsertCurrent)
		p.runAgainBtn = appkit.IconButton(appkit.Icon{Symbol: "play"}, runAgainTitle, p.RunAgain)
		p.openJobBtn = appkit.IconButton(appkit.Icon{Symbol: openJobSymbol}, openJobTitle, p.OpenJob)
		p.openWinBtn = appkit.IconButton(appkit.Icon{Symbol: "macwindow.on.rectangle"}, openWindowTitle, func() {
			if p.host.onPopOut != nil {
				p.host.onPopOut()
			}
		})

		// A plan stage's Names | $n switch (stagepanel_darwin.go).
		p.stepMode = appkit.NewSegmented(stepNamesLabels, func(i int) { p.s.SetStepNames(i == 0) })
		p.stepMode.SetRounded()
		appkit.SetToolTip(p.stepMode.View, "Show plan steps with readable names or as the plan's $n variables")

		p.actions = objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:",
			objc.Array(p.stepMode.View, p.queryButton, p.insertBtn, p.runAgainBtn, p.openJobBtn, p.refreshBtn, p.openWinBtn))
	}

	objc.Msg(p.actions, "setSpacing:", actionSpacing)
	// A stack view hugs weakly; without this it stretches over the title's
	// space and its icons drift left with the leading gravity. A stack has
	// no intrinsic size, so content hugging would not apply here.
	objc.Msg(p.actions, "setHuggingPriority:forOrientation:", float32(hugRequired), int64(0))

	p.View = appkit.NewView()
	content := appkit.NewView()

	subviews := []objc.ID{p.title, p.copyButton, p.subtitle, p.actions, p.seg.View, content}
	if p.notice != objc.Nil {
		subviews = append(subviews, p.notice)
	}

	for _, v := range subviews {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	appkit.AddFilling(content, p.schema.Scroll, 0)
	appkit.AddFilling(content, p.details.Scroll, 0)

	p.rows = newRowInspector(rowInspectorOptions{
		Post: p.post, Notify: p.host.notify, NotifyError: p.host.notifyError, InsertPath: p.insertPathFn(), Colors: p.host.jsonColors,
	})
	appkit.AddFilling(content, p.rows.View(), 0)
	appkit.AddFilling(content, p.newPreview(), 0)
	appkit.AddFilling(content, p.newPartitions(), 0)
	appkit.AddCenteredWrapping(content, p.status, inspectorCenteredInset)

	p.schemaEmpty = appkit.SecondaryLabel("")
	appkit.AddCenteredWrapping(content, p.schemaEmpty, inspectorCenteredInset)
	appkit.SetHidden(p.schemaEmpty, true)

	p.detailsEmpty = appkit.SecondaryLabel("No details to show.")
	appkit.AddCenteredWrapping(content, p.detailsEmpty, inspectorCenteredInset)
	appkit.SetHidden(p.detailsEmpty, true)

	safeTop := objc.Msg(objc.Msg(p.View, "safeAreaLayoutGuide"), "topAnchor")
	lead, trail := appkit.Anchor(p.View, "leadingAnchor"), appkit.Anchor(p.View, "trailingAnchor")
	subtitleTop := appkit.Equal(appkit.Anchor(p.subtitle, "topAnchor"), appkit.Anchor(p.title, "bottomAnchor"), subtitleGap)
	objc.Msg(subtitleTop, "setPriority:", subtitlePullPrio)
	constraints := []objc.ID{
		appkit.Equal(appkit.Anchor(p.title, "topAnchor"), safeTop, inspectorInset),
		appkit.Equal(appkit.Anchor(p.title, "leadingAnchor"), lead, inspectorInset),
		// A wrapping label has no intrinsic width, so the title is pinned
		// to the icons: with only an upper bound it collapses.
		appkit.Equal(appkit.Anchor(p.title, "trailingAnchor"), appkit.Anchor(p.copyButton, "leadingAnchor"), -copyGap),
		appkit.Equal(appkit.Anchor(p.copyButton, "firstBaselineAnchor"), appkit.Anchor(p.title, "firstBaselineAnchor"), 0),
		// The copy button keeps its frame while hidden, so it pins the
		// actions to the title's first line whether or not it shows.
		appkit.Equal(appkit.Anchor(p.actions, "centerYAnchor"), appkit.Anchor(p.copyButton, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.actions, "trailingAnchor"), trail, -inspectorInset),
		// The subtitle sits under the title, and under the icons when they
		// reach lower than the title's line; it spans the full width, so
		// a long subtitle would otherwise run beneath them.
		appkit.GreaterOrEqual(appkit.Anchor(p.subtitle, "topAnchor"), appkit.Anchor(p.title, "bottomAnchor"), subtitleGap),
		appkit.GreaterOrEqual(appkit.Anchor(p.subtitle, "topAnchor"), appkit.Anchor(p.copyButton, "bottomAnchor"), subtitleGap),
		appkit.GreaterOrEqual(appkit.Anchor(p.subtitle, "topAnchor"), appkit.Anchor(p.actions, "bottomAnchor"), subtitleGap),
		subtitleTop,
		appkit.Equal(appkit.Anchor(p.subtitle, "leadingAnchor"), lead, inspectorInset),
		appkit.Equal(appkit.Anchor(p.seg.View, "topAnchor"), appkit.Anchor(p.subtitle, "bottomAnchor"), segGap),
		appkit.Equal(appkit.Anchor(p.seg.View, "leadingAnchor"), lead, inspectorInset),
		appkit.Equal(appkit.Anchor(p.seg.View, "trailingAnchor"), trail, -inspectorInset),
		appkit.Equal(appkit.Anchor(content, "topAnchor"), appkit.Anchor(p.seg.View, "bottomAnchor"), 8),
		appkit.Equal(appkit.Anchor(content, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(content, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(content, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	}

	if p.notice != objc.Nil {
		constraints = append(constraints,
			appkit.Equal(appkit.Anchor(p.subtitle, "trailingAnchor"), appkit.Anchor(p.notice, "leadingAnchor"), -8),
			appkit.Equal(appkit.Anchor(p.notice, "firstBaselineAnchor"), appkit.Anchor(p.subtitle, "firstBaselineAnchor"), 0),
			appkit.Equal(appkit.Anchor(p.notice, "trailingAnchor"), trail, -inspectorInset),
		)
	} else {
		constraints = append(constraints,
			appkit.Equal(appkit.Anchor(p.subtitle, "trailingAnchor"), trail, -inspectorInset),
		)
	}

	appkit.Activate(constraints...)
	p.empty = newInspectorEmpty(p.View)

	// The copy button sits just before the actions; setActions drops the
	// gap when they are hidden (jobs), so it then ends at the inset. The
	// constraint is retained because setActions changes it later.
	p.copyToActions = objc.Retain(appkit.Equal(appkit.Anchor(p.copyButton, "trailingAnchor"), appkit.Anchor(p.actions, "leadingAnchor"), -actionSpacing))
	appkit.Activate(p.copyToActions)
	p.setActions(app.ObjectInfo{}, "")

	p.setState(stateEmpty)

	return p
}

// newInspectorEmpty adds the inspector's empty state to view, centred as
// macOS inspectors show one: "No Selection" and what to select, in the
// secondary label color.
func newInspectorEmpty(view objc.ID) objc.ID {
	title := appkit.WrappingLabel("No Selection", 0)
	objc.Msg(title, "setFont:", appkit.UIFont(inspectorEmptySize, appkit.WeightSemibold, false))
	hint := appkit.WrappingLabel("Select a table, view, routine or model in the explorer.", 0)

	for _, l := range []objc.ID{title, hint} {
		objc.Msg(l, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))
		objc.Msg(l, "setAlignment:", appkit.TextAlignmentCenter)
		appkit.UseAutoLayout(l)
	}

	stack := objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(title, hint))
	objc.Msg(stack, "setOrientation:", int64(1)) // vertical
	objc.Msg(stack, "setAlignment:", int64(9))   // NSLayoutAttributeCenterX
	objc.Msg(stack, "setSpacing:", 4.0)
	appkit.UseAutoLayout(stack)
	objc.Msg(view, "addSubview:", stack)

	appkit.Activate(
		appkit.Equal(appkit.Anchor(stack, "centerXAnchor"), appkit.Anchor(view, "centerXAnchor"), 0),
		appkit.Equal(appkit.Anchor(stack, "centerYAnchor"), appkit.Anchor(view, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(stack, "widthAnchor"), appkit.Anchor(view, "widthAnchor"), -2*inspectorCenteredInset),
		// Wrapping labels fill the stack's width so they wrap at it.
		appkit.Equal(appkit.Anchor(title, "widthAnchor"), appkit.Anchor(stack, "widthAnchor"), 0),
		appkit.Equal(appkit.Anchor(hint, "widthAnchor"), appkit.Anchor(stack, "widthAnchor"), 0),
	)

	return stack
}

// EmptyStateShown reports whether the inspector shows its empty state
// (tests and smoke checks).
func (p *InspectorPane) EmptyStateShown() bool { return !objc.Send[bool](p.empty, "isHidden") }

// post schedules fn on the main thread through this pane's window guard.
func (p *InspectorPane) post(fn func()) { p.host.post(fn) }

// editorShell is the editor window editor-targeting actions act on: the
// owning Shell when docked, or the active editor window when detached.
func (p *InspectorPane) editorShell() *Shell {
	if p.s != nil {
		return p.s
	}

	if p.host.app != nil {
		return p.host.app.Main()
	}

	return nil
}

// runner is the Runner previews and dry-run estimates use.
func (p *InspectorPane) runner() *app.Runner {
	if p.host.runner != nil {
		return p.host.runner()
	}

	return nil
}

// billingProject is the app's billing project ("" in standalone tests).
func (p *InspectorPane) billingProject() string {
	if p.host.app != nil {
		return p.host.app.BillingProject()
	}

	return ""
}

// insertPathFn is the value tree's Insert Path in Editor callback.
func (p *InspectorPane) insertPathFn() func(string) {
	if p.s == nil && p.host.app == nil {
		return nil
	}

	return func(path string) {
		if sh := p.editorShell(); sh != nil {
			sh.Editor.InsertText(path)
		}
	}
}

// recordInspected records the inspected object in the layout (docked only).
func (p *InspectorPane) recordInspected(info *app.ObjectInfo) {
	if !p.host.detached {
		p.s.recordInspected(info)
	}
}

// CanOpenWindow reports whether the shown object or job can open in a
// separate inspector window.
func (p *InspectorPane) CanOpenWindow() bool {
	return app.CanOpenInspectorWindow(p.current, p.job != nil)
}

// OpenWindowButton returns the docked inspector's pop-out button (smoke).
func (p *InspectorPane) OpenWindowButton() objc.ID { return p.openWinBtn }

// MoreButton returns the detached inspector's three-dots button (smoke).
func (p *InspectorPane) MoreButton() objc.ID { return p.moreBtn }

type inspectorState int

const (
	stateEmpty inspectorState = iota
	stateLoading
	stateError
	stateReady
	stateRow // a result row, as a tree or JSON (p.rows)
)

func (p *InspectorPane) setState(st inspectorState) {
	appkit.SetHidden(p.empty, st != stateEmpty)
	appkit.SetHidden(p.seg.View, st != stateReady)
	appkit.SetHidden(p.status, st == stateReady || st == stateRow)
	appkit.SetHidden(p.rows.View(), st != stateRow)

	if st != stateReady {
		appkit.SetHidden(p.schemaEmpty, true)
		appkit.SetHidden(p.detailsEmpty, true)
		appkit.SetHidden(p.schema.Scroll, true)
		appkit.SetHidden(p.details.Scroll, true)
		appkit.SetHidden(p.previewHolder, true)
		appkit.SetHidden(p.parts.holder, true)
	}
}

// ShowSections shows prepared detail sections (plan stages).
func (p *InspectorPane) ShowSections(title, subtitle string, sections []app.Section) {
	p.recordInspected(nil)
	p.stopStageTypes() // a stage's own load starts after this
	p.gen++
	p.rows.Leave()
	p.beforeRow = nil
	p.current = app.ObjectInfo{Kind: app.KindPlaceholder, Name: title}

	p.setTitle(title)
	p.setSubtitle(subtitle)
	p.setActions(app.ObjectInfo{}, "")
	p.stageShown = true
	p.layoutActions(false, false)
	p.schemaSrc.set(nil)
	p.detailsSrc.set(sections)
	p.schema.Reload(0)
	p.details.Reload(0)
	p.details.Expand(0, true)
	p.detailsFit.Fit(true)
	p.seg.SetEnabled(segSchema, false)
	p.seg.SetEnabled(segPreview, false)
	p.seg.SetEnabled(segPartitions, false)
	p.table = nil
	p.resetPreview()
	p.resetPartitions()
	p.setState(stateReady)
	p.seg.Select(segDetails)
	p.showSegment(segDetails)
}

// ShowRow shows one result row as a typed value tree, revealing and
// selecting focus (a value path such as "items[1].sku"; "" for none).
func (p *InspectorPane) ShowRow(fields []results.Field, row []any, index int64, focus string) {
	p.recordInspected(nil)
	p.cancelFetches()
	p.gen++
	p.rows.ShowTree(fields, row, index, focus)
	p.showRowHeading()
}

// showRowHeading heads the row p.rows just started showing: title,
// subtitle and the copy button, and shows the row view.
func (p *InspectorPane) showRowHeading() {
	if p.current.Kind != app.KindPlaceholder && p.current.Name != "" {
		prev := p.current
		p.beforeRow = &prev
	}

	title, subtitle := p.rows.Heading()
	p.current = app.ObjectInfo{Kind: app.KindPlaceholder, Name: title}

	p.setTitle(title)
	p.setSubtitle(subtitle)
	p.setActions(app.ObjectInfo{}, "")
	appkit.SetIconTip(p.copyButton, copyIcon, p.rows.CopyTip())
	appkit.SetHidden(p.copyButton, false)
	p.setState(stateRow)
}

// LeaveRow closes the transient Row Inspector view and restores the previously
// inspected catalog object or job (or the empty state when none preceded it).
func (p *InspectorPane) LeaveRow(win objc.ID) bool {
	if p == nil || objc.Send[bool](p.rows.View(), "isHidden") {
		return false
	}

	switch {
	case p.beforeRow != nil:
		prev := *p.beforeRow
		p.beforeRow = nil
		if p.table != nil && p.table.TableReference != nil && p.table.TableReference.TableId == prev.Name {
			p.ShowTable(prev, p.table)
		} else {
			p.Show(prev)
		}
	case p.job != nil:
		p.ShowJob(p.job.ref)
	default:
		p.rows.Leave()
		p.setTitle("")
		p.setSubtitle("")
		p.setActions(app.ObjectInfo{}, "")
		p.setState(stateEmpty)
	}

	if ip, ok := inspectorVimPane(win, p); ok && ip.focus != nil {
		ip.focus()
	} else if sh := p.editorShell(); sh != nil && sh.Window == win {
		if bp, ok := sh.bottomVimPane(); ok && bp.focus != nil {
			bp.focus()
		} else {
			sh.Editor.Focus()
		}
	}

	return true
}

// ValueRows reports visible value-tree rows and the selected path (smoke).
func (p *InspectorPane) ValueRows() (int64, string) { return p.rows.ValueRows() }

// ValueFontFamily is the font family of the value tree's value cell in
// row ("" without one; smoke).
func (p *InspectorPane) ValueFontFamily(row int64) string { return p.rows.valueFontFamily(row) }

// jsonColors are the JSON view's token colors (nil without one).
func (s *Shell) jsonColors() map[results.JSONKind]objc.ID {
	if s == nil || s.JSON == nil {
		return nil
	}

	return s.JSON.colors
}

// valueSource flattens a ValueNode tree into outline handles.
type valueSource struct {
	nodes    map[uint64]*results.ValueNode
	children map[uint64][]uint64
	parent   map[uint64]uint64
	byPath   map[string]uint64
}

func (s *valueSource) set(tree []results.ValueNode) {
	s.nodes = make(map[uint64]*results.ValueNode)
	s.children = make(map[uint64][]uint64)
	s.parent = make(map[uint64]uint64)
	s.byPath = make(map[string]uint64)

	next := uint64(1)

	var add func(parent uint64, ns []results.ValueNode)

	add = func(parent uint64, ns []results.ValueNode) {
		for i := range ns {
			id := next
			next++
			s.nodes[id], s.parent[id], s.byPath[ns[i].Path] = &ns[i], parent, id
			s.children[parent] = append(s.children[parent], id)
			add(id, ns[i].Children)
		}
	}

	add(0, tree)
}

func (s *valueSource) ancestors(id uint64) []uint64 {
	var out []uint64
	for p := s.parent[id]; p != 0; p = s.parent[p] {
		out = append([]uint64{p}, out...)
	}

	return out
}

func (s *valueSource) Children(parent uint64) []uint64 { return s.children[parent] }
func (s *valueSource) Expandable(item uint64) bool     { return len(s.children[item]) > 0 }

func (s *valueSource) Cell(item uint64) appkit.OutlineCell {
	n, ok := s.nodes[item]
	if !ok || n == nil {
		return appkit.OutlineCell{}
	}

	return appkit.OutlineCell{Title: n.Name, Wrap: true, CharWrap: needsCharWrap(n.Name)}
}

func (s *valueSource) CellText(item uint64, column string) appkit.CellText {
	n, ok := s.nodes[item]
	if !ok || n == nil {
		return appkit.CellText{}
	}

	switch column {
	case "value":
		return appkit.CellText{
			Text:      n.Display,
			Secondary: n.Null || len(n.Children) > 0,
			Italic:    n.Null,
			Wrap:      true,
			CharWrap:  needsCharWrap(n.Display),
			Mono:      !n.Null && len(n.Children) == 0,
			// A value or NULL, drawn in the results font when one is set;
			// a record's or array's summary keeps the interface font.
			Data: len(n.Children) == 0,
		}
	case "type":
		return appkit.CellText{Text: n.Type, Secondary: true, Wrap: true, CharWrap: needsCharWrap(n.Type)}
	}

	return appkit.CellText{}
}

func (p *InspectorPane) showSegment(i int) {
	// A table without columns shows a plain note in place of the schema.
	noColumns := len(p.schemaSrc.fields) == 0
	appkit.SetHidden(p.schemaEmpty, i != segSchema || !noColumns)
	appkit.SetHidden(p.schema.Scroll, i != segSchema || noColumns)
	// Likewise an object without detail rows, in place of bare headers.
	noDetails := p.detailsSrc.empty()
	appkit.SetHidden(p.detailsEmpty, i != segDetails || !noDetails)
	appkit.SetHidden(p.details.Scroll, i != segDetails || noDetails)
	appkit.SetHidden(p.previewHolder, i != segPreview)
	appkit.SetHidden(p.parts.holder, i != segPartitions)

	switch i {
	case segSchema:
		p.schemaFit.Fit(true)
	case segDetails:
		p.detailsFit.Fit(true)
	case segPreview:
		p.preparePreview()
	case segPartitions:
		p.preparePartitions()
	}
}

// schemaColumnMin is the minimum width of each schema column; schemaColumnMax
// caps each column's default auto-fit width (Description may grow past its
// default cap when the inspector panel has spare space, up to its full content
// width; double-clicking any column divider fits that column to its content).
var (
	schemaColumnMin = map[string]float64{"name": 80, "type": 48, "description": 80}
	schemaColumnMax = map[string]float64{"name": 300, "type": 200, "attr": 100, "description": 300}
)

// detailsFitOptions fit a Property/Value list (Details, Job info): Value
// takes what is left, and long values wrap.
var detailsFitOptions = columnFitOptions{
	Fill: []string{"value"}, Min: map[string]float64{"key": 70, "value": 100},
}

// resetColumnFits drops hand-sized columns and fits the inspector's
// lists again (Reset Interface).
func (p *InspectorPane) resetColumnFits() {
	for _, f := range []*columnFit{p.schemaFit, p.detailsFit} {
		f.o.ResetUserSizes()
		f.Fit(true)
	}

	p.rows.ResetFits()
}

// showSchemaColumns hides the Type, Attr and Description columns when
// no field has a value for them.
func (p *InspectorPane) showSchemaColumns(fields []app.SchemaField) {
	values := map[string]func(app.SchemaField) string{
		"type":        func(f app.SchemaField) string { return f.Type },
		"attr":        app.SchemaField.Attr,
		"description": func(f app.SchemaField) string { return f.Description },
	}

	for id, value := range values {
		p.schema.SetColumnHidden(id, !anyField(fields, value))
	}
}

// anyField reports whether some field, nested ones included, has a
// non-empty value.
func anyField(fields []app.SchemaField, value func(app.SchemaField) string) bool {
	for _, f := range fields {
		if value(f) != "" || anyField(f.Children, value) {
			return true
		}
	}

	return false
}

// Current returns the object being shown.
func (p *InspectorPane) Current() app.ObjectInfo { return p.current }

// SchemaRows reports visible schema rows (smoke checks).
func (p *InspectorPane) SchemaRows() int64 { return p.schema.Rows() }

// DetailRows reports visible detail rows (smoke checks).
func (p *InspectorPane) DetailRows() int64 { return p.details.Rows() }

// SchemaFields reports the number of schema fields, nested included.
func (p *InspectorPane) SchemaFields() int { return len(p.schemaSrc.fields) }

// SegmentEnabled reports whether tab i can be clicked (smoke checks).
func (p *InspectorPane) SegmentEnabled(i int) bool { return p.seg.Enabled(i) }

// SchemaEmptyText returns the Schema tab's "has no columns" note and
// whether it shows in place of the schema list (smoke checks).
func (p *InspectorPane) SchemaEmptyText() (string, bool) {
	shown := !objc.Send[bool](p.schemaEmpty, "isHidden") && objc.Send[bool](p.schema.Scroll, "isHidden")

	return appkit.StringValue(p.schemaEmpty), shown
}

// Segment reports the selected tab (0 schema, 1 details).
func (p *InspectorPane) Segment() int { return p.seg.Selected() }

// StatusText reports the loading/error message.
func (p *InspectorPane) StatusText() string { return objc.GoString(objc.Msg(p.status, "stringValue")) }

// SegmentGeometry describes the segmented control (smoke diagnostics).
func (p *InspectorPane) SegmentGeometry() string {
	f := objc.Send[appkit.Rect](p.seg.View, "frame")
	w0 := objc.Send[appkit.Rect](p.seg.Button(0), "frame").Size.Width
	w1 := objc.Send[appkit.Rect](p.seg.Button(1), "frame").Size.Width
	en := p.seg.Enabled(1)

	return fmt.Sprintf("frame %.0fx%.0f at %.0f,%.0f; widths %.0f/%.0f; details enabled %v; hidden %v",
		f.Size.Width, f.Size.Height, f.Origin.X, f.Origin.Y, w0, w1, en, objc.Send[bool](p.seg.View, "isHidden"))
}

// SegmentView returns the segmented control (smoke diagnostics).
func (p *InspectorPane) SegmentView() objc.ID { return p.seg.View }

// TitleView returns the title label (smoke checks).
func (p *InspectorPane) TitleView() objc.ID { return p.title }

// SubtitleView returns the subtitle label (smoke checks).
func (p *InspectorPane) SubtitleView() objc.ID { return p.subtitle }

// StatusView returns the loading/error status label (smoke checks).
func (p *InspectorPane) StatusView() objc.ID { return p.status }

// TabBar returns the inspector tab bar (smoke checks).
func (p *InspectorPane) TabBar() *appkit.TabBar { return p.seg }

// SchemaOutline returns the schema outline view (smoke checks).
func (p *InspectorPane) SchemaOutline() *appkit.Outline { return p.schema }

// DetailsOutline returns the details outline view (smoke checks).
func (p *InspectorPane) DetailsOutline() *appkit.Outline { return p.details }

// SQLColorCount counts the distinct text colors of the details row keyed
// "SQL" as drawn (its first 4096 characters; 0 without that row; smoke
// checks).
func (p *InspectorPane) SQLColorCount() int {
	return sqlColorCount(p.details, p.detailsSrc, "SQL")
}

func sqlColorCount(o *appkit.Outline, src *detailsSource, key string) int {
	for item, r := range src.rows {
		if r.Key != key {
			continue
		}

		row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
		col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("value"))

		if row < 0 || col < 0 {
			return 0
		}

		cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)
		as := appkit.CellAttributedString(cell)
		if as == objc.Nil {
			return 0
		}

		n := min(objc.Send[uint64](as, "length"), 4096)
		key := objc.String("NSColor")

		var colors []objc.ID

		for i := range n {
			c := objc.Msg(as, "attribute:atIndex:effectiveRange:", key, i, objc.Nil)
			if !slices.ContainsFunc(colors, func(x objc.ID) bool { return x == c || objc.Send[bool](x, "isEqual:", c) }) {
				colors = append(colors, c)
			}
		}

		return len(colors)
	}

	return 0
}

// ValuesOutline returns the value-tree outline view (smoke checks).
func (p *InspectorPane) ValuesOutline() *appkit.Outline { return p.rows.values }

// ViewPromptViews returns the preview container, prompt stack, and prompt label (smoke checks).
func (p *InspectorPane) ViewPromptViews() (holder, prompt, text objc.ID) {
	return p.previewHolder, p.viewPrompt, p.prompt.body
}

// ShowTable loads table metadata directly on the main thread (smoke checks).
func (p *InspectorPane) ShowTable(info app.ObjectInfo, tbl *bigquery.Table) {
	p.recordInspected(&info)
	p.cancelFetches()
	p.gen++
	p.rows.Leave()
	p.beforeRow = nil
	if info.FullID() != p.current.FullID() {
		p.leaveObject()
	}

	p.current = info
	p.setTitle(displayName(info))
	p.setSubtitle(info.Kind.String() + " · " + info.FullID())
	p.setActions(info, info.FullID())
	p.prefetchView(info)
	p.apply(p.gen, info, tbl, nil)
}

// leaveObject drops what belongs to the shown object before another one
// replaces it: its metadata, preview and schema column sizes, and a
// Details pick. Details is kept only for the object it was picked on, so
// the next table opens on Schema; the first object a pane shows (launch
// restore, a new inspector window) keeps the tab it was given.
func (p *InspectorPane) leaveObject() {
	p.table = nil
	p.resetPreview()
	p.resetPartitions()
	p.schema.ResetUserSizes() // hand sizes belong to one object's schema

	if p.wantSeg == segDetails && (p.current.Project != "" || p.current.Name != "") {
		p.wantSeg = segSchema

		if !p.host.detached {
			p.s.recordInspectorTab(segSchema)
		}
	}
}

// prefetchView has the catalog start finding a view's partition column,
// which its preview may need, whatever tab shows.
func (p *InspectorPane) prefetchView(info app.ObjectInfo) {
	if rn := p.runner(); info.Kind == app.KindView && rn != nil {
		rn.PrefetchView(info.ObjectRef())
	}
}

// SetPricing sets the slot-time price and currency shown for inspected jobs.
func (p *InspectorPane) SetPricing(pr app.Pricing) { p.fmt.Pricing = pr }

// cancelFetches cancels any in-flight object metadata or job fetch.
func (p *InspectorPane) cancelFetches() {
	p.stopStageTypes()

	if p.metaCancel != nil {
		p.metaCancel()
		p.metaCancel = nil
	}

	if p.jobCancel != nil {
		p.jobCancel()
		p.jobCancel = nil
	}

	if p.layoutCancel != nil {
		p.layoutCancel()
		p.layoutCancel = nil
	}
}

func (p *InspectorPane) metaContext() context.Context {
	p.cancelFetches()

	ctx, cancel := context.WithCancel(context.Background())
	p.metaCancel = cancel

	return ctx
}

// Close cancels in-flight metadata, job, and row-tree goroutines and releases
// retained constraints (window closed).
func (p *InspectorPane) Close() {
	p.cancelFetches()
	p.stageNext = nil
	p.stagePlan = nil
	p.gen++
	p.rows.Close()
	p.closePartitions()
	if p.preview != nil {
		p.preview.Reset()
		p.preview.releaseShades()
	}

	if p.copyToActions != objc.Nil {
		objc.Release(p.copyToActions)
		p.copyToActions = objc.Nil
	}
}

// beginJob prepares the inspector for a job load and returns its generation
// and placeholder ObjectInfo.
func (p *InspectorPane) beginJob(ref bq.JobRef) (uint64, app.ObjectInfo) {
	p.recordInspected(nil)
	p.cancelFetches()
	p.resetPartitions() // a view's plan in flight must not list into the job
	p.gen++
	p.rows.Leave()
	p.beforeRow = nil

	info := app.ObjectInfo{Kind: app.KindPlaceholder, Project: ref.Project, Name: ref.JobID}
	p.current = info

	p.setTitle(ref.JobID)
	p.setSubtitle("job · " + ref.Project + " · " + ref.Location)
	p.setActions(app.ObjectInfo{}, ref.JobID)
	p.showJobActions(ref)
	appkit.SetString(p.status, "Loading…")
	p.setState(stateLoading)

	return p.gen, info
}

// ShowJob displays a job's details (from the job history).
func (p *InspectorPane) ShowJob(ref bq.JobRef) {
	if p.jobs == nil {
		return
	}

	gen, info := p.beginJob(ref)
	f := p.fmt
	jobCtx := p.jobContext()

	go func() {
		ctx, cancel := context.WithTimeout(jobCtx, metadataTimeout)
		defer cancel()

		job, err := p.jobs.GetJob(ctx, ref)

		// Formatting and highlighting the SQL can take a while: not on
		// the main thread.
		var v jobView
		if err == nil {
			v = jobView{job: job, sections: f.JobSections(job)}
		}

		p.post(func() { p.apply(gen, info, v, err) })
	}()
}

// ShowJobDetails displays an already-fetched job (sharing a single GetJob RPC
// with JobPane when opening a job document).
func (p *InspectorPane) ShowJobDetails(ref bq.JobRef, job *bigquery.Job, err error) {
	gen, info := p.beginJob(ref)
	if err != nil {
		p.apply(gen, info, nil, err)

		return
	}

	f := p.fmt

	go func() {
		v := jobView{job: job, sections: f.JobSections(job)}
		p.post(func() { p.apply(gen, info, v, nil) })
	}()
}

// jobView is a job with its detail sections, built off the main thread.
type jobView struct {
	job      *bigquery.Job
	sections []app.Section
}

// Show displays an explorer object, fetching its metadata off the main thread.
func (p *InspectorPane) Show(info app.ObjectInfo) {
	p.recordInspected(&info)
	p.cancelFetches()
	p.gen++
	p.rows.Leave()
	p.beforeRow = nil
	gen := p.gen

	// Re-selecting the same object keeps its preview (and running query).
	if info.FullID() != p.current.FullID() {
		p.leaveObject()
	}

	p.current = info

	p.setTitle(displayName(info))
	p.setSubtitle(info.Kind.String() + " · " + info.FullID())
	p.setActions(info, info.FullID())

	if info.Kind == app.KindProject || info.Kind == app.KindPlaceholder {
		p.apply(gen, info, nil, nil)

		return
	}

	p.prefetchView(info)

	if v, ok := p.cached(info.FullID()); ok {
		p.apply(gen, info, v, nil)

		return
	}

	appkit.SetString(p.status, "Loading…")
	p.setState(stateLoading)

	metaCtx := p.metaContext()

	go func() {
		ctx, cancel := context.WithTimeout(metaCtx, metadataTimeout)
		defer cancel()

		v, err := p.fetch(ctx, info)
		if err == nil {
			p.store(info.FullID(), v)
		}

		p.post(func() { p.apply(gen, info, v, err) })
	}()
}

const (
	copyGap     = 6.0 // between the title and the copy button
	segGap      = 14.0
	subtitleGap = 2.0
	// subtitlePullPrio keeps the subtitle against the title unless an icon
	// reaches lower (NSLayoutPriorityDefaultLow).
	subtitlePullPrio = float32(250)
	actionSpacing    = 2.0 // between the icons' frames (each has a margin)
	hugLowest        = 1
	hugRequired      = 1000
)

// setActions shows the copy button (copying copyText) and the editor
// actions that fit the object: Query for tables and table-like objects,
// Insert Reference for those and routines. It forgets the job Run Again
// would run; ShowJob sets it after. ShowRow and ShowRowJSON show the
// copy button after it, for the row.
func (p *InspectorPane) setActions(info app.ObjectInfo, copyText string) {
	p.job = nil
	p.stageShown = false
	p.stagePlan = nil
	p.copyText = copyText
	appkit.SetHidden(p.copyButton, copyText == "")

	if copyText != "" {
		appkit.SetIconTip(p.copyButton, copyIcon, copyIDTip)
	}

	p.layoutActions(queryable(info), info.CanInsert())
}

// layoutActions shows the editor actions given and, for a job, Run Again
// and Open Job (docked), or the three-dots menu button (detached).
func (p *InspectorPane) layoutActions(query, insert bool) {
	var shown bool

	refresh := p.canRefresh()
	appkit.SetHidden(p.refreshBtn, !refresh)

	if p.host.detached {
		more := p.host.onMoreMenu != nil
		shown = more || refresh
		appkit.SetHidden(p.moreBtn, !more)
		appkit.SetHidden(p.actions, !shown)
	} else {
		job := p.job != nil
		popOut := p.host.onPopOut != nil && p.CanOpenWindow()
		shown = (query || insert || job || refresh || popOut || p.stageShown) && p.s != nil
		appkit.SetHidden(p.stepMode.View, !p.stageShown)
		appkit.SetHidden(p.queryButton, !query)
		appkit.SetHidden(p.insertBtn, !insert)
		appkit.SetHidden(p.runAgainBtn, !job)
		appkit.SetHidden(p.openJobBtn, !job)
		appkit.SetHidden(p.openWinBtn, !popOut)
		appkit.SetHidden(p.actions, !shown)
	}

	gap := 0.0
	if shown {
		gap = actionSpacing
	}

	objc.Msg(p.copyToActions, "setConstant:", -gap)
}

// QueryObject queries the currently inspected table/view in the current query
// (when !newQuery) or in a new query (when newQuery).
func (p *InspectorPane) QueryObject(newQuery bool) bool {
	if p == nil || !p.current.HasTableSchema() {
		return false
	}

	sh := p.editorShell()
	if sh == nil {
		return false
	}

	if newQuery {
		sh.QueryInNewQuery(p.current)
	} else {
		sh.Editor.AppendText(selectStar(p.current))
		objc.Msg(sh.Window, "makeKeyAndOrderFront:", objc.Nil)
		sh.Editor.Focus()
	}

	return true
}

// PopOutWindow opens the currently inspected object or job in a detached
// InspectorWindow when supported.
func (p *InspectorPane) PopOutWindow() bool {
	if p == nil || !p.CanOpenWindow() {
		return false
	}

	if p.host.onPopOut != nil {
		p.host.onPopOut()

		return true
	}

	if sh := p.editorShell(); sh != nil {
		if p.job != nil {
			sh.OpenJobInspectorWindow(p.job.ref)
		} else {
			sh.OpenObjectInspectorWindow(p.current)
		}

		return true
	}

	return false
}

// copySchemaJSON copies the selected field's schema JSON (or the whole table's
// schema JSON when item is a group heading or 0).
func (p *InspectorPane) copySchemaJSON(item uint64) bool {
	if p == nil || p.table == nil || !p.current.HasTableSchema() {
		return false
	}

	name := p.current.FullID()
	load := app.TableLoaded(p.table)
	if f, ok := p.schemaSrc.fields[item]; ok && !f.Group {
		p.copySchema(&app.SchemaCopy{Name: name, Load: load, Path: p.schemaSrc.pathParts(item)})

		return true
	}

	p.copySchema(&app.SchemaCopy{Name: name, Load: load})

	return true
}

// QueryCurrent appends a SELECT of the shown object to the editor and
// focuses it; a ⌘-click puts it in a new query instead.
func (p *InspectorPane) QueryCurrent() {
	sh := p.editorShell()
	if sh == nil {
		return
	}

	if appkit.CommandClick() {
		sh.QueryInNewQuery(p.current)

		return
	}

	sh.Editor.AppendText(selectStar(p.current))
	sh.Editor.Focus()
}

// InsertCurrent inserts the shown object's SQL reference at the editor's
// cursor and focuses it.
func (p *InspectorPane) InsertCurrent() {
	sh := p.editorShell()
	if sh == nil {
		return
	}

	sh.Editor.InsertText(p.current.SQLName())
	sh.Editor.Focus()
}

// ActionViews returns the copy button and the action row (smoke checks).
func (p *InspectorPane) ActionViews() (copyButton, actions objc.ID) { return p.copyButton, p.actions }

// CopyText returns what the copy button copies (smoke checks).
func (p *InspectorPane) CopyText() string { return p.copyText }

func displayName(info app.ObjectInfo) string {
	switch info.Kind {
	case app.KindProject:
		return info.Project
	case app.KindDataset:
		return info.Dataset
	default:
		return info.Name
	}
}

func (p *InspectorPane) fetch(ctx context.Context, info app.ObjectInfo) (any, error) {
	switch info.Kind {
	case app.KindDataset:
		return p.be.GetDataset(ctx, info.DatasetRef())
	case app.KindRoutine:
		return p.be.GetRoutine(ctx, info.ObjectRef())
	case app.KindModel:
		return p.be.GetModel(ctx, info.ObjectRef())
	default:
		return p.be.GetTable(ctx, info.ObjectRef())
	}
}

func (p *InspectorPane) cached(key string) (any, bool) { return p.cache.Get(key) }

// loadedTable is the tables.get reply in loaded metadata v: the table,
// or the view a ViewTable carries.
func loadedTable(v any) (*bigquery.Table, bool) {
	switch x := v.(type) {
	case *bigquery.Table:
		return x, x != nil
	case app.ViewTable:
		return x.Table, x.Table != nil
	default:
		return nil, false
	}
}

// askViewLayout asks the catalog for view t's partitioning and
// clustering, which tables.get leaves out, and shows the view again with
// them if the answer comes while it still shows (gen). The answer
// replaces t in the cache, so the next visit shows it at once; a refresh
// drops it. Without a runner, a catalog or an answer in time, the view
// stays as it is.
func (p *InspectorPane) askViewLayout(gen uint64, info app.ObjectInfo, t *bigquery.Table) {
	rn := p.runner()
	if rn == nil || info.Kind != app.KindView || t == nil || t.Type != "VIEW" {
		return
	}

	if p.layoutCancel != nil {
		p.layoutCancel()
	}

	ctx, cancel := context.WithCancel(context.Background())
	p.layoutCancel = cancel
	ref, key := info.ObjectRef(), info.FullID()

	go func() {
		defer cancel()

		v, ok := rn.ViewLayout(ctx, ref, t)
		if !ok {
			return
		}

		p.post(func() {
			if gen != p.gen {
				return
			}

			p.store(key, v)
			p.apply(gen, info, v, nil)
		})
	}()
}

func (p *InspectorPane) store(key string, v any) { p.cache.Put(key, v) }

// apply runs on the main thread; stale responses (older gen) are dropped.
func (p *InspectorPane) apply(gen uint64, info app.ObjectInfo, v any, err error) {
	if gen != p.gen {
		return
	}

	if err != nil {
		appkit.SetString(p.status, "Could not load metadata: "+err.Error())
		p.setState(stateError)
		p.jobLoaded(nil, err)

		return
	}

	var (
		fields   []app.SchemaField
		sections []app.Section
	)

	switch x := v.(type) {
	case *bigquery.Table:
		p.table = x
		fields = app.SchemaTree(x)
		sections = p.fmt.TableSections(x)

		if info.Kind == app.KindShardGroup && len(info.Shards) > 0 {
			sections = append([]app.Section{{Title: "Sharded table", Rows: []app.Detail{
				{Key: "Shards", Value: app.Count(uint64(len(info.Shards)))},
				{Key: "Newest", Value: info.Shards[0], Mono: true},
				{Key: "Oldest", Value: info.Shards[len(info.Shards)-1], Mono: true},
			}}}, sections...)
		}

		p.askViewLayout(gen, info, x)
	case app.ViewTable:
		p.table = x.Table
		fields = x.SchemaTree()
		sections = p.fmt.ViewSections(x)
	case *bigquery.Dataset:
		sections = p.fmt.DatasetSections(x)
	case *bigquery.Routine:
		sections = p.fmt.RoutineSections(x)
	case *bigquery.Model:
		fields = app.ModelSchema(x)
		sections = p.fmt.ModelSections(x)
	case jobView:
		sections = x.sections
		p.jobLoaded(x.job, nil)
	default:
		sections = []app.Section{{Title: "Project", Rows: []app.Detail{{Key: "Project ID", Value: info.Project, Mono: true}}}}
	}

	t := p.startShowTimer()

	p.withRowHeightBatch(func() { p.layoutLoaded(gen, info, v, fields, sections, t) })
	t.mark("heights")
	p.reportSlowShow(info, sections, t)
}

// layoutLoaded fills the Schema and Details lists with a loaded object
// and shows its tab (apply's main-thread work), marking each step on t.
func (p *InspectorPane) layoutLoaded(gen uint64, info app.ObjectInfo, v any, fields []app.SchemaField, sections []app.Section, t *showTimer) {
	p.schemaSrc.set(fields)
	p.detailsSrc.set(sections)

	// Columns no field fills are hidden. Reload before unhiding so
	// NSOutlineView does not query stale handles. Fitting runs once for the
	// active segment inside showSegment below.
	p.schema.Reload(0)
	p.schema.ExpandAll(p.schemaSrc.groups())
	p.showSchemaColumns(fields)
	t.mark("schema")
	p.details.Reload(0)
	t.mark("details_reload")
	p.details.Expand(0, true)
	t.mark("details_expand")

	// Both tabs follow the value received: p.table may still hold the
	// previous table while a job is shown.
	tbl, isTable := loadedTable(v)
	hasSchema := len(fields) > 0
	canSchema := hasSchema || isTable
	canPreview := isTable // a shard group previews its newest shard
	// A table-like object without fields still opens its Schema tab, which
	// says so, rather than looking broken.
	p.seg.SetEnabled(segSchema, canSchema)
	appkit.SetString(p.schemaEmpty, "This "+info.Kind.String()+" has no columns.")
	p.seg.SetEnabled(segPreview, canPreview)
	canPartitions := isTable && app.CanListPartitions(tbl)
	p.seg.SetEnabled(segPartitions, canPartitions)
	p.setState(stateReady)

	// Keep the tab the user picked when the new object has it, unless
	// ShowPreview or ShowSchema asked for a specific tab on this load.
	seg := segDetails

	switch {
	case p.forceSegGen != 0 && p.forceSegGen == gen:
		switch {
		case p.forceSeg == segPreview && canPreview:
			seg = segPreview
		case p.forceSeg == segSchema && canSchema:
			seg = segSchema
		}
	case p.wantSeg == segPreview && canPreview:
		seg = segPreview
	case p.wantSeg == segPartitions && canPartitions:
		seg = segPartitions
	case p.wantSeg == segDetails:
	case hasSchema:
		seg = segSchema
	}

	p.seg.Select(seg)
	p.showSegment(seg)
	t.mark("tab")
}

func (p *InspectorPane) schemaMenu(item uint64) []appkit.MenuItem {
	f, ok := p.schemaSrc.fields[item]
	if !ok || f.Group {
		return nil
	}

	path := p.schemaSrc.path(item)

	return append([]appkit.MenuItem{
		{Title: "Insert Field Name", Symbol: "text.insert", Mirror: true, Run: func() {
			if sh := p.editorShell(); sh != nil {
				sh.Editor.InsertText(path)
			}
		}},
		{Title: "Copy Field Name", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(f.Name) }},
		{Title: "Copy Field Path", Symbol: "link", Run: func() { appkit.CopyToPasteboard(path) }},
	}, p.schemaJSONItems(item)...)
}

func (p *InspectorPane) detailsMenu(item uint64) []appkit.MenuItem {
	r, ok := p.detailsSrc.rows[item]
	if !ok {
		return nil
	}

	sh := p.editorShell()

	if r.Body != nil {
		return p.detailsSrc.sqlMenu(item, sh, redrawDetails(p.details, p.detailsFit))
	}

	if r.Table != nil && sh != nil {
		return sh.tableMenu(*r.Table)
	}

	if r.Step != nil {
		kind := strings.TrimSuffix(r.Key, " ⓘ")
		raw := app.FormatStepText(kind, r.Value)
		items := []appkit.MenuItem{
			{Title: "Copy Step", Symbol: copyIcon.Symbol, Run: func() { appkit.CopyToPasteboard(raw) }},
		}

		if namedBody := r.Step.Text(true); namedBody != "" && namedBody != r.Value {
			named := app.FormatStepText(kind, namedBody)
			items = append(items, appkit.MenuItem{
				Title: "Copy Step (Names)", Symbol: copyIcon.Symbol,
				Run: func() { appkit.CopyToPasteboard(named) },
			})
		}

		return items
	}

	return []appkit.MenuItem{
		{Title: "Copy Value", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(r.Value) }},
		{Title: "Copy Property and Value", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(r.Key + ": " + r.Value) }},
	}
}

// schemaSource flattens a SchemaField tree into outline handles.
type schemaSource struct {
	fields   map[uint64]*app.SchemaField
	children map[uint64][]uint64
	parent   map[uint64]uint64
}

func (s *schemaSource) set(fields []app.SchemaField) {
	s.fields = make(map[uint64]*app.SchemaField)
	s.children = make(map[uint64][]uint64)
	s.parent = make(map[uint64]uint64)

	next := uint64(1)

	var add func(parent uint64, fs []app.SchemaField)

	add = func(parent uint64, fs []app.SchemaField) {
		for i := range fs {
			id := next
			next++
			s.fields[id] = &fs[i]
			s.parent[id] = parent
			s.children[parent] = append(s.children[parent], id)
			add(id, fs[i].Children)
		}
	}

	add(0, fields)
}

// path is the field's dotted path; group headings are not part of it.
func (s *schemaSource) path(id uint64) string {
	var parts []string

	for ; id != 0; id = s.parent[id] {
		if f := s.fields[id]; !f.Group {
			parts = append([]string{f.Name}, parts...)
		}
	}

	return strings.Join(parts, ".")
}

// groups returns the top-level group headings, to expand on load.
func (s *schemaSource) groups() []uint64 {
	var out []uint64

	for _, id := range s.children[0] {
		if s.fields[id].Group {
			out = append(out, id)
		}
	}

	return out
}

func (s *schemaSource) Children(parent uint64) []uint64 { return s.children[parent] }
func (s *schemaSource) Expandable(item uint64) bool     { return len(s.children[item]) > 0 }

func (s *schemaSource) Cell(item uint64) appkit.OutlineCell {
	f, ok := s.fields[item]
	if !ok || f == nil {
		return appkit.OutlineCell{}
	}

	if f.Group {
		return appkit.OutlineCell{Title: f.Name, Group: true}
	}

	return appkit.OutlineCell{Title: f.Name, ToolTip: f.Description, Wrap: true, CharWrap: needsCharWrap(f.Name)}
}

func (s *schemaSource) CellText(item uint64, column string) appkit.CellText {
	f, ok := s.fields[item]
	if !ok || f == nil {
		return appkit.CellText{}
	}

	switch column {
	case "type":
		return appkit.CellText{Text: f.Type, Mono: true, Wrap: true, CharWrap: needsCharWrap(f.Type)}
	case "attr":
		// Keys stand out in the accent color; other codes stay quiet. The
		// tooltip spells every code out.
		cell := appkit.CellText{Text: f.Attr(), Secondary: true, ToolTip: f.AttrDetail()}
		if f.PKRank > 0 || len(f.ForeignKeys) > 0 {
			cell.Color = appkit.SystemColor("controlAccentColor")
		}

		return cell
	case "description":
		return appkit.CellText{Text: f.Description, Secondary: true, Wrap: true, CharWrap: needsCharWrap(f.Description), ToolTip: f.Description}
	}

	return appkit.CellText{}
}

// detailsSource shows sections as group rows with key/value children.
type detailsSource struct {
	titles   map[uint64]string
	rows     map[uint64]app.Detail
	children map[uint64][]uint64
	// sqlColors color SQL rows by token kind (nil: plain SQL; a missing
	// kind uses the label color). Set by Shell.restyle.
	sqlColors map[app.SQLKind]objc.ID
	// sqlRows is Format SQL's state per row and format its queue
	// (sqlrow_darwin.go); set forgets the rows' state and bumps gen, so
	// results for the rows shown before are dropped.
	sqlRows map[uint64]*sqlRowState
	gen     uint64
	format  sqlFormatQueue
	// shell gives rows naming a table their buttons (nil: panes built
	// alone in tests show none, or detached windows resolve app.Main()).
	shell *Shell
	app   *App
	post  func(func())
	fail  func(string, error)
	// view is the details outline view (its appearance colours chips).
	view objc.ID
	// stepVars shows plan steps in the $n form (false: Names); selVar
	// is the variable whose chips are marked (plan.NoVar: none).
	stepVars bool
	selVar   int
	// call is the call picked in the Exec Graph, whose uses the steps
	// mark ("": none).
	call string
}

func (s *detailsSource) set(sections []app.Section) {
	s.titles = make(map[uint64]string)
	s.rows = make(map[uint64]app.Detail)
	s.children = make(map[uint64][]uint64)
	s.sqlRows = nil
	s.selVar = plan.NoVar
	s.gen++

	next := uint64(1)

	for _, sec := range sections {
		sid := next
		next++
		s.titles[sid] = sec.Title
		s.children[0] = append(s.children[0], sid)

		for _, r := range sec.Rows {
			s.rows[next] = r
			s.children[sid] = append(s.children[sid], next)
			next++
		}
	}
}

// empty reports whether no section has a row (titles alone count as
// empty).
func (s *detailsSource) empty() bool { return len(s.rows) == 0 }

func (s *detailsSource) Children(parent uint64) []uint64 { return s.children[parent] }
func (s *detailsSource) Expandable(item uint64) bool     { return len(s.children[item]) > 0 }

func (s *detailsSource) Cell(item uint64) appkit.OutlineCell {
	if t, ok := s.titles[item]; ok {
		return appkit.OutlineCell{Title: t, Group: true}
	}

	r := s.rows[item]

	return appkit.OutlineCell{Title: r.Key, Wrap: true, CharWrap: needsCharWrap(r.Key), ToolTip: r.KeyTip}
}

func (s *detailsSource) CellText(item uint64, column string) appkit.CellText {
	r, ok := s.shownRow(item)
	if !ok || column != "value" {
		return appkit.CellText{}
	}

	if r.Step != nil {
		return s.stepCell(r)
	}

	if len(r.SQL) > 0 || r.Body != nil {
		// A text view, not a text field (bug 02: see
		// appkit/outline_body_darwin.go). No tooltip: it would repeat up
		// to app.MaxShownSQLBytes of SQL.
		return appkit.CellText{Text: r.Value, Mono: r.Mono, Wrap: true, CharWrap: needsCharWrap(r.Value), Spans: s.sqlSpans(r.SQL), Body: true}
	}

	cell := appkit.CellText{Text: r.Value, Mono: r.Mono, Wrap: true, CharWrap: needsCharWrap(r.Value), ToolTip: r.Value}
	if r.Table != nil {
		if sh := s.targetShell(); sh != nil {
			cell.Buttons = sh.tableButtons(*r.Table)
		}
	}

	return cell
}

func (s *detailsSource) targetShell() *Shell {
	if s.shell != nil {
		return s.shell
	}

	if s.app != nil {
		return s.app.Main()
	}

	return nil
}

// sqlSpans colors SQL runs (nil without theme colors).
func (s *detailsSource) sqlSpans(spans []app.SQLSpan) []appkit.Span {
	if s.sqlColors == nil {
		return nil
	}

	out := make([]appkit.Span, len(spans))
	for i, sp := range spans {
		out[i] = appkit.Span{Text: sp.Text, Color: s.sqlColors[sp.Kind]}
	}

	return out
}

// needsCharWrap reports whether s contains any whitespace-delimited token
// longer than charWrapTokenRunes (such as KMS keys, gs:// URIs, table/job IDs,
// URLs, emails, or UUID labels) that would overflow narrow columns under word wrap.
func needsCharWrap(s string) bool {
	for tok := range strings.FieldsSeq(s) {
		if utf8.RuneCountInString(tok) > charWrapTokenRunes {
			return true
		}
	}

	return false
}

func (p *InspectorPane) setTitle(text string) {
	appkit.SetHidden(p.empty, true) // something is shown, whichever path shows it
	appkit.SetString(p.title, text)

	mode := lineBreakWordWrap
	if needsCharWrap(text) {
		mode = lineBreakCharWrap
	}

	objc.Msg(p.title, "setLineBreakMode:", mode)
}

func (p *InspectorPane) setSubtitle(text string) {
	appkit.SetString(p.subtitle, text)

	mode := lineBreakWordWrap
	if needsCharWrap(text) {
		mode = lineBreakCharWrap
	}

	objc.Msg(p.subtitle, "setLineBreakMode:", mode)
}

// newPreview builds the Preview tab: a results grid, and a prompt with a
// Run Preview Query button for views (whose preview runs a query).
func (p *InspectorPane) newPreview() objc.ID {
	p.preview = newResultsPane(p.post)
	p.preview.Notify = p.host.notify
	p.preview.NotifyError = p.host.notifyError
	p.preview.Fail = p.host.fail
	p.preview.Inspect = p.host.onPreviewInspect
	p.preview.SetEmptyText(previewEmptyText)

	p.prompt = newPreviewPrompt(func() { p.LoadViewPreview() })
	p.viewPrompt = p.prompt.stack

	p.previewHolder = appkit.NewCanvas(nil)
	appkit.SetCanvasFocusable(p.previewHolder, true)
	appkit.AddFilling(p.previewHolder, p.preview.View, 0)
	appkit.UseAutoLayout(p.viewPrompt)
	objc.Msg(p.previewHolder, "addSubview:", p.viewPrompt)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(p.viewPrompt, "centerXAnchor"), appkit.Anchor(p.previewHolder, "centerXAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.viewPrompt, "centerYAnchor"), appkit.Anchor(p.previewHolder, "centerYAnchor"), 0),
		appkit.LessOrEqualConst(appkit.Anchor(p.viewPrompt, "widthAnchor"), previewPromptWidth),
		appkit.GreaterOrEqual(appkit.Anchor(p.viewPrompt, "leadingAnchor"), appkit.Anchor(p.previewHolder, "leadingAnchor"), inspectorCenteredInset),
		appkit.LessOrEqual(appkit.Anchor(p.viewPrompt, "trailingAnchor"), appkit.Anchor(p.previewHolder, "trailingAnchor"), -inspectorCenteredInset),
	)
	appkit.SetHidden(p.viewPrompt, true)
	appkit.SetHidden(p.previewHolder, true)

	return p.previewHolder
}

const previewPromptWidth = 300.0

// previewEmptyText is the Preview tab's text when nothing is previewed.
const previewEmptyText = "Select a table to preview its rows."

// showViewPrompt shows or hides the view prompt. While it shows, the
// preview pane's empty text is blank: both are centered on the holder,
// and the two texts would print over each other.
func (p *InspectorPane) showViewPrompt(show bool) {
	empty := previewEmptyText
	if show {
		empty = ""
	}

	p.preview.SetEmptyText(empty)
	appkit.SetHidden(p.viewPrompt, !show)
}

// isView reports whether the current object previews through a query.
func (p *InspectorPane) isView() bool {
	return p.table != nil && (p.table.Type == "VIEW" || p.table.Type == "MATERIALIZED_VIEW")
}

// resetPreview stops any preview of the previous object.
func (p *InspectorPane) resetPreview() {
	p.previewFor = ""
	p.prompt.stopEstimate()
	p.preview.Reset()
	p.showViewPrompt(false)
}

// preparePreview starts a table preview (Storage Read API, free) or offers
// to run the view's query.
func (p *InspectorPane) preparePreview() {
	id := p.current.FullID()
	if p.table == nil || p.previewFor == id {
		return
	}

	rn := p.runner()
	if rn == nil {
		return
	}

	p.previewFor = id

	if p.isView() {
		p.preview.Reset()
		p.prompt.set(app.ViewPromptFor(p.table.Type, p.billingProject(), rn.PreviewRows()))
		p.startEstimate()
		p.showViewPrompt(true)

		return
	}

	p.showViewPrompt(false)
	p.preview.Show(rn.PreviewTable(p.current.ObjectRef(), p.table)) // metadata already loaded
	p.preview.SetStyleKey(previewStyleKey(p.current.ObjectRef()))
}

// LoadViewPreview runs the view preview query (capped at [ui.preview] rows
// and 10 seconds, under the user's byte limit and with their labels).
func (p *InspectorPane) LoadViewPreview() {
	rn := p.runner()
	if p.table == nil || rn == nil || p.host.app == nil {
		return
	}

	req, err := p.host.app.previewRequest(p.table.Location)
	if err != nil {
		if p.s != nil {
			p.s.problem(configProblem(err))
		} else {
			p.host.fail("Preview", err)
		}

		return
	}

	p.showViewPrompt(false)
	p.preview.Show(rn.PreviewQuery(p.current.ObjectRef(), req, app.PreviewQueryTimeout))
	p.preview.SetStyleKey(previewStyleKey(p.current.ObjectRef()))
}

// TableLoaded reports whether the current table's metadata has arrived.
func (p *InspectorPane) TableLoaded() bool {
	return p.table != nil && p.table.TableReference != nil && p.table.TableReference.TableId == p.current.Name
}

// PreviewPane is the Preview tab's results pane (smoke checks).
func (p *InspectorPane) PreviewPane() *ResultsPane { return p.preview }

// ViewPromptVisible reports whether the view prompt is shown.
func (p *InspectorPane) ViewPromptVisible() bool { return !objc.Send[bool](p.viewPrompt, "isHidden") }

// ShowPreview shows info on the Preview tab, its preview started again
// from fresh metadata: a statement may have just replaced the object (a
// statement summary's Preview). The tab the user picks for other objects
// stays as it was. The caller drops info's cached metadata first.
func (p *InspectorPane) ShowPreview(info app.ObjectInfo) {
	if info.FullID() == p.current.FullID() {
		p.table = nil // the old metadata must not start the new preview
		p.resetPreview()
		p.forgetPartitions(info.FullID()) // the statement may have changed them
	}

	p.forceSegGen = p.gen + 1 // the Show below: it bumps gen first
	p.forceSeg = segPreview
	p.Show(info)
}

// ShowSchema shows info on the Schema tab, even when another tab was
// last picked, without changing the remembered tab (wantSeg).
func (p *InspectorPane) ShowSchema(info app.ObjectInfo) {
	p.forceSegGen = p.gen + 1 // the Show below: it bumps gen first
	p.forceSeg = segSchema
	p.Show(info)
}

// SelectSegment switches tabs as if clicked (View ▸ Inspector, smoke checks).
func (p *InspectorPane) SelectSegment(i int) {
	p.seg.Select(i)
	p.wantSeg = i
	p.parts.armed = p.parts.armed || i == segPartitions
	p.showSegment(i)

	if !p.host.detached {
		p.s.recordInspectorTab(i)
	}
}

// refreshTitle names the inspector's Refresh button and menu item.
const refreshTitle = "Refresh"

// canRefresh reports whether the inspector shows something Refresh
// reloads: a catalog object or a job, not a result row or a plan stage.
func (p *InspectorPane) canRefresh() bool {
	return !p.stageShown && app.CanOpenInspectorWindow(p.current, p.job != nil)
}

// RefreshButton is the inspector's Refresh button (tests and smoke checks).
func (p *InspectorPane) RefreshButton() objc.ID { return p.refreshBtn }

// Refresh reloads what the inspector shows: an object's metadata, which
// every window's inspector cache drops, and with it every tab (Schema,
// Details, Preview, Partitions and the rest), or a job fetched again.
func (p *InspectorPane) Refresh() {
	if !p.canRefresh() {
		return
	}

	if p.job == nil && p.host.app != nil {
		p.host.app.forgetMetadata(p.current.FullID())
	}

	p.RefreshCurrent()
}

// RefreshCurrent drops cached metadata for the shown object or job and
// reloads it, resetting any loaded preview.
func (p *InspectorPane) RefreshCurrent() {
	if p.job != nil {
		p.ShowJob(p.job.ref)

		return
	}

	if !app.CanOpenInspectorWindow(p.current, false) {
		return
	}

	p.cache.Delete(p.current.FullID())
	p.table = nil
	p.resetPreview()
	p.forgetPartitions(p.current.FullID())
	p.Show(p.current)
}

// cachedLoaded returns the cached metadata for the currently shown catalog
// object, or p.table when loaded via ShowTable (nil if not cached).
func (p *InspectorPane) cachedLoaded() any {
	if p.job != nil || !app.CanOpenInspectorWindow(p.current, false) {
		return nil
	}

	if v, ok := p.cached(p.current.FullID()); ok {
		return v
	}

	if p.table != nil {
		return p.table
	}

	return nil
}

func (p *InspectorPane) addVimControlTargets(c *targetCollector) {
	if c.full() || p == nil {
		return
	}

	for _, btn := range []objc.ID{p.copyButton, p.queryButton, p.insertBtn, p.refreshBtn, p.runAgainBtn, p.openJobBtn, p.openWinBtn, p.moreBtn} {
		c.addButton(btn)
	}

	if p.stepMode != nil {
		c.addSegmented(p.stepMode, p.stepMode.Enabled, func(i int) {
			if p.s != nil {
				p.stepMode.Select(i)
				p.s.SetStepNames(i == 0)
			}
		})
	}

	p.addVimSegmentTargets(c)
	p.addVimTabActionTargets(c)
}

func (p *InspectorPane) addVimSegmentTargets(c *targetCollector) {
	if p.seg == nil || !appkit.IsVisible(p.seg.View) {
		return
	}

	for i := range p.seg.Len() {
		if !p.seg.Enabled(i) {
			continue
		}

		idx := i
		if r, ok := appkit.ViewRectInContent(c.win, p.seg.Button(i)); ok {
			c.add(r, func() {
				p.SelectSegment(idx)
				if ip, ok := inspectorVimPane(c.win, p); ok && ip.focus != nil {
					ip.focus()
				}
			})
		}
	}
}

func (p *InspectorPane) addVimTabActionTargets(c *targetCollector) {
	if p.Segment() == segPreview && p.preview != nil {
		c.addButton(p.preview.exportButton)
		if p.prompt != nil {
			c.addButton(p.prompt.button)
		}
	}

	if p.Segment() == segPartitions && p.parts != nil {
		c.addButton(p.parts.picker)
		c.addButton(p.parts.refresh)
	}
}

func (p *InspectorPane) addVimViewportTargets(c *targetCollector) {
	if c.full() || p == nil {
		return
	}

	if p.rows != nil && p.rows.values != nil && appkit.IsVisible(p.rows.values.View) {
		c.addOutlineTargets(p.rows.values)

		return
	}

	switch p.Segment() {
	case segSchema:
		c.addOutlineTargets(p.schema)
	case segDetails:
		c.addOutlineTargets(p.details)
	case segPreview:
		if p.preview != nil {
			c.addTableTargets(p.preview.Table, true)
		}
	case segPartitions:
		if p.parts != nil && p.parts.pane != nil {
			c.addTableTargets(p.parts.pane.Table, true)
		}
	}
}
