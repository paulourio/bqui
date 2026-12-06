//go:build darwin

package ui

import (
	"log/slog"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/objc"
)

// LineageStats time the main thread's lineage work (profile checks).
type LineageStats struct {
	Applies, Relayouts int
	Apply, Relayout    time.Duration // the last apply; the last relayout (worker)
	MaxApply           time.Duration
}

// lineageCtl runs one editor window's lineage: it asks the pipeline for
// graphs while the tab or the lineage window is visible, follows the
// window's document, keeps each surface's view state and applies results
// on the main thread (see docs/lineage.md, Pipeline). Main thread only,
// except pipe and worker.
type lineageCtl struct {
	s       *Shell
	pipe    *lineageview.Pipeline
	worker  *lineageview.Worker
	tracker *lineageview.Tracker

	// tab is the Lineage tab's pane, built only while lineage is on;
	// host holds it in the bottom pane (tabViews[TabLineage]).
	tab      *LineagePane
	host     objc.ID
	tabViews lineageview.Views
	win      *lineageWindow // nil while closed
	winViews lineageview.Views

	gen     uint64 // bumped when the document changes: older results drop
	doc     string
	dir     dag.Dir
	names   lineageview.Names
	metrics lineageview.Metrics
	shown   lineageview.Shown
	visTab  bool // the tab shows (and lineage is on)
	visWin  bool // the window is open (and lineage is on)

	stats LineageStats

	// focus is the document line of the statement the job tree picked
	// (0: none, or not in the open query), focusPicked that a statement
	// is picked; both kept across rebuilds.
	focus       int
	focusPicked bool
}

func newLineageCtl(s *Shell) *lineageCtl {
	c := &lineageCtl{s: s, pipe: lineageview.NewPipeline(), worker: lineageview.NewWorker(s.main), dir: lineageview.DefaultDir, names: lineageview.DefaultNames}
	c.tracker = lineageview.NewTracker(func(d time.Duration, fn func()) func() {
		t := time.AfterFunc(d, func() { s.main(fn) })

		return func() { t.Stop() }
	}, 0, c.staleChanged)
	c.host = appkit.NewView()

	return c
}

// buildTab builds the tab's pane, once lineage is on.
func (c *lineageCtl) buildTab() {
	if c.tab == nil {
		c.tab = newLineagePane(c, false)
		appkit.AddFilling(c.host, c.tab.View, 0)
	}
}

// dropTab takes the tab's pane down: lineage is off, so nothing of it
// stays.
func (c *lineageCtl) dropTab() {
	if c.tab != nil {
		objc.Msg(c.tab.View, "removeFromSuperview")
		c.tab = nil
	}
}

// setEnabled follows the switch. Off, it drops the request, the
// builder's memo, the layout cache, the scenes, the stale timer and the
// view states; nothing is parsed for lineage until it is on again. On,
// nothing builds until the tab shows (sync).
func (c *lineageCtl) setEnabled(on bool) {
	if on {
		c.buildTab()
		c.sync()

		return
	}

	c.closeWindow()
	c.visTab, c.visWin = false, false
	c.pipe.Disable()
	c.drop()
	c.dropTab()
	c.tabViews.Clear()
	c.winViews.Clear()
}

// on reports whether [ui.lineage] enabled is on.
func (c *lineageCtl) on() bool { return c.s.App != nil && c.s.lineageOn }

// visible reports whether any surface shows.
func (c *lineageCtl) visible() bool { return c.visTab || c.visWin }

// sync starts or stops building as the surfaces show or hide: a surface
// that shows sends a request and asks the tables loader for one more
// fetch; a hidden one drops its scene, and with nothing shown the
// request, the scenes and the layout cache go.
func (c *lineageCtl) sync() {
	tab := c.on() && c.tab != nil && c.s.tabs != nil && c.s.SelectedTab() == TabLineage && !c.s.ContentCollapsed()
	win := c.on() && c.win != nil

	if tab == c.visTab && win == c.visWin {
		return
	}

	shown := (tab && !c.visTab) || (win && !c.visWin)

	if !tab && c.visTab {
		c.tab.capture(c.tabViews.Get(c.doc))
		c.tab.clear()
	}

	c.visTab, c.visWin = tab, win
	c.s.syncDocTablesVisible()

	if !c.visible() {
		c.drop()

		return
	}

	if m := appkit.UISize(1); c.metrics.Scale != m {
		c.metrics = captureLineageMetrics()
	}

	c.publish()

	if shown && c.s.Workbooks != nil {
		c.s.Workbooks.tables.loader.Refresh()
	}
}

// panes are the open surfaces.
func (c *lineageCtl) panes() []*LineagePane {
	var out []*LineagePane
	if c.tab != nil {
		out = append(out, c.tab)
	}

	if c.win != nil {
		out = append(out, c.win.pane)
	}

	return out
}

// viewsOf are pane's view states.
func (c *lineageCtl) viewsOf(p *LineagePane) *lineageview.Views {
	if p.inWindow {
		return &c.winViews
	}

	return &c.tabViews
}

// drop forgets what was built: nothing is visible, or lineage is off.
func (c *lineageCtl) drop() {
	c.pipe.SetRequest(nil)
	c.pipe.Drop()
	c.worker.Bump()
	c.tracker.Stop()
	c.shown = lineageview.Shown{}

	for _, p := range c.panes() {
		p.clear()
	}
}

// follow points lineage at the editor's document (key: Workspace.DocKey).
func (c *lineageCtl) follow(doc string) {
	if doc == c.doc {
		return
	}

	for _, p := range c.panes() {
		if c.doc != "" {
			p.capture(c.viewsOf(p).Get(c.doc))
		}

		p.clear()
	}

	c.doc = doc
	c.gen++
	c.worker.Bump()
	c.tracker.Stop()
	c.shown = lineageview.Shown{}
	c.publish()

	if c.win != nil {
		objc.Msg(c.win.window, "setTitle:", objc.String(c.windowTitle()))
	}
}

// publish sends the current request: the document, the direction, the
// fonts and copies of the visible surfaces' views.
func (c *lineageCtl) publish() {
	if !c.visible() {
		c.pipe.SetRequest(nil)

		return
	}

	r := &lineageview.Request{
		Gen: c.gen, Doc: c.doc, Dir: c.dir, Names: c.names, Project: c.s.BillingProject(), Metrics: c.metrics,
	}
	if c.visTab {
		r.Tab = c.tabViews.Get(c.doc).Clone()
	}

	if c.visWin {
		r.Win = c.winViews.Get(c.doc).Clone()
	}

	c.pipe.SetRequest(r)
}

// apply shows a result (main thread). A result for another document, or
// from before the document changed, is dropped.
func (c *lineageCtl) apply(res *lineageview.Result) {
	if res.Gen != c.gen || res.Doc != c.doc || !c.visible() {
		return
	}

	if res.Err != nil {
		slog.Default().Warn("lineage", "error", res.Err)

		return
	}

	if res.Scene == nil {
		return
	}

	t0 := time.Now()
	c.shown = c.tracker.Apply(res.Scene)

	if c.shown.Scene == res.Scene {
		if res.Tab != nil && c.visTab {
			c.tab.show(res.Scene, res.Tab, res.Req.Names, c.tabViews.Get(c.doc))
		}

		if res.Win != nil && c.visWin {
			c.win.pane.show(res.Scene, res.Win, res.Req.Names, c.winViews.Get(c.doc))
		}
	}

	for _, p := range c.panes() {
		p.chrome(c.shown)
		p.focusLine(c.focus, c.focusPicked)
	}

	// The user toggled, switched direction or names, or rescaled while this was
	// built: lay the new scene out for what they see now.
	if c.shown.Scene == res.Scene && lineageview.NeedsRelayout(res, c.pipe.Request()) {
		for _, p := range c.panes() {
			c.relayout(p)
		}
	}

	d := time.Since(t0)
	c.stats.Applies++
	c.stats.Apply, c.stats.MaxApply = d, max(c.stats.MaxApply, d)
}

// focusLine selects, in every surface, the statement box that starts on
// document line line, where the job tree's picked statement is (picked
// false: none is picked). A picked statement without a box (line 0, or no
// box there) selects nothing and says the open query does not match.
func (c *lineageCtl) focusLine(line int, picked bool) {
	c.focus, c.focusPicked = line, picked

	for _, p := range c.panes() {
		p.focusLine(line, picked)
	}
}

// staleChanged redraws after the stale timer greyed the graph.
func (c *lineageCtl) staleChanged() {
	c.shown = c.tracker.Shown()

	for _, p := range c.panes() {
		p.chrome(c.shown)
	}
}

// toggle expands or collapses a box in pane's view, without a rebuild.
func (c *lineageCtl) toggle(p *LineagePane, key uint64) {
	if p.scene == nil {
		return
	}

	c.viewsOf(p).Get(c.doc).Toggle(p.scene, key)
	c.publish()
	c.relayout(p)
}

// setExpanded expands (all) or collapses every box in pane's view.
func (c *lineageCtl) setExpanded(p *LineagePane, all bool) {
	if p.scene == nil {
		return
	}

	v := c.viewsOf(p).Get(c.doc)
	if all {
		v.ExpandAll(p.scene)
	} else {
		v.CollapseAll()
	}

	c.publish()
	c.relayout(p)
}

// setDir lays the graph out in direction dir (Shell.setLineageDir).
func (c *lineageCtl) setDir(dir dag.Dir) {
	if dir == c.dir {
		return
	}

	c.dir = dir
	c.publish()

	for _, p := range c.panes() {
		c.relayout(p)
	}
}

// setNames shows table names in detail nm (Shell.setLineageNames).
func (c *lineageCtl) setNames(nm lineageview.Names) {
	if nm == c.names {
		return
	}

	c.names = nm
	c.publish()

	for _, p := range c.panes() {
		c.relayout(p)
	}
}

// relayout lays pane's scene out again for its view on the worker.
func (c *lineageCtl) relayout(p *LineagePane) {
	sc := p.scene
	if sc == nil {
		return
	}

	views := c.viewsOf(p)
	v, dir, nm, m, gen := views.Get(c.doc).Clone(), c.dir, c.names, c.metrics, c.gen

	c.worker.Submit(func() func() {
		t0 := time.Now()

		lay, err := c.pipe.Relayout(sc, v, dir, nm, m)
		d := time.Since(t0)

		return func() {
			if err != nil {
				slog.Default().Warn("lineage relayout", "error", err)

				return
			}

			if c.gen != gen || p.scene != sc {
				return
			}

			c.stats.Relayouts++
			c.stats.Relayout = d
			p.setLayout(&lay, nm, views.Get(c.doc))
		}
	})
}

// rescale measures the fonts again at the new interface size and lays
// the graph out again.
func (c *lineageCtl) rescale() {
	if !c.visible() {
		return
	}

	c.metrics = captureLineageMetrics()
	c.publish()

	for _, p := range c.panes() {
		c.relayout(p)
	}
}

// captureLineageMetrics measures the canvas fonts' advances (main
// thread), so labels can be measured on the build goroutine.
func captureLineageMetrics() lineageview.Metrics {
	font := func(size, weight float64) lineageview.FontMetrics {
		f := appkit.UIFont(size, weight, false)

		var m lineageview.FontMetrics

		for c := ' '; c <= '~'; c++ {
			w := appkit.TextSize(string(c), f).Width
			m.ASCII[c-' '] = w
			m.Other = max(m.Other, w)
		}

		m.Other = max(m.Other, appkit.TextSize("中", f).Width, appkit.TextSize("↻", f).Width)
		m.Line = appkit.TextSize("Ag", f).Height

		return m
	}

	return lineageview.Metrics{
		Title:  font(lineageview.TitleSize, appkit.WeightSemibold),
		Detail: font(lineageview.DetailSize, appkit.WeightRegular),
		Badge:  font(lineageview.BadgeSize, appkit.WeightMedium),
		Scale:  appkit.UISize(1),
	}
}

// --- Accessors for smoke and VM tests ---------------------------------------

// Lineage is the window's Lineage tab (smoke checks).
func (s *Shell) Lineage() *LineagePane { return s.lineage.tab }

// LineagePipeline is the window's lineage pipeline (smoke checks).
func (s *Shell) LineagePipeline() *lineageview.Pipeline { return s.lineage.pipe }

// LineageStats are the main thread's lineage timings (profile checks).
func (s *Shell) LineageStats() LineageStats { return s.lineage.stats }

// LineageDir is the lineage graph's direction (smoke checks).
func (s *Shell) LineageDir() dag.Dir { return s.lineage.dir }

// SetLineageDir lays every window's lineage out in direction dir, as the
// canvas menu does (smoke checks).
func (s *Shell) SetLineageDir(dir dag.Dir) { s.setLineageDir(dir) }

// LineageNames is the lineage graph's table name detail (smoke checks).
func (s *Shell) LineageNames() lineageview.Names { return s.lineage.names }

// SetLineageNames shows table names in detail nm in every window, as
// the canvas menu's Names does (smoke checks).
func (s *Shell) SetLineageNames(nm lineageview.Names) { s.setLineageNames(nm) }

// LineageRetained reports whether the window's lineage still holds a
// scene, a layout or a buffer built from one: false while it is hidden
// or switched off (smoke and profile checks).
func (s *Shell) LineageRetained() bool {
	c := s.lineage
	if c.shown.Scene != nil || c.tracker.Shown().Scene != nil || c.pipe.CacheStats().Entries > 0 {
		return true
	}

	for _, p := range c.panes() {
		if p.retains() {
			return true
		}
	}

	return false
}

// LineageShown is what the Lineage tab shows (smoke checks).
func (s *Shell) LineageShown() lineageview.Shown { return s.lineage.shown }
