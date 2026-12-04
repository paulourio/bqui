//go:build darwin

package ui

import (
	"log/slog"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineageview"
)

// LineageStats time the main thread's lineage work (profile checks).
type LineageStats struct {
	Applies, Relayouts int
	Apply, Relayout    time.Duration // the last apply; the last relayout (worker)
	MaxApply           time.Duration
}

// lineageCtl runs one editor window's lineage: it asks the pipeline for
// graphs while the tab is visible, follows the window's document, keeps
// each surface's view state and applies results on the main thread (see
// docs/lineage.md, Pipeline). Main thread only, except pipe and worker.
type lineageCtl struct {
	s       *Shell
	pipe    *lineageview.Pipeline
	worker  *lineageview.Worker
	tracker *lineageview.Tracker

	tab      *LineagePane
	tabViews lineageview.Views

	gen     uint64 // bumped when the document changes: older results drop
	doc     string
	dir     dag.Dir
	metrics lineageview.Metrics
	shown   lineageview.Shown
	visible bool // the tab shows (and lineage is on)

	stats LineageStats
}

func newLineageCtl(s *Shell) *lineageCtl {
	c := &lineageCtl{s: s, pipe: lineageview.NewPipeline(), worker: lineageview.NewWorker(s.main), dir: dag.LeftToRight}
	c.tracker = lineageview.NewTracker(func(d time.Duration, fn func()) func() {
		t := time.AfterFunc(d, func() { s.main(fn) })

		return func() { t.Stop() }
	}, 0, c.staleChanged)
	c.tab = newLineagePane(c, false)

	return c
}

// setEnabled follows the switch. Off, it drops the request, the
// builder's memo, the layout cache, the scenes, the stale timer and the
// view states; nothing is parsed for lineage until it is on again. On,
// nothing builds until the tab shows (sync).
func (c *lineageCtl) setEnabled(on bool) {
	if on {
		c.sync()

		return
	}

	c.tab.capture(c.tabViews.Get(c.doc))
	c.visible = false
	c.pipe.Disable()
	c.drop()
	c.tabViews.Clear()
}

// on reports whether [ui.lineage] enabled is on.
func (c *lineageCtl) on() bool { return c.s.App != nil && c.s.lineageOn }

// sync starts or stops building as the tab shows or hides: shown, it
// sends a request and asks the tables loader for one more fetch; hidden,
// it drops the request, the scenes and the layout cache.
func (c *lineageCtl) sync() {
	vis := c.on() && c.s.tabs != nil && c.s.SelectedTab() == TabLineage && !c.s.ContentCollapsed()
	if vis == c.visible {
		return
	}

	c.visible = vis

	if !vis {
		c.tab.capture(c.tabViews.Get(c.doc))
		c.drop()

		return
	}

	if m := appkit.UISize(1); c.metrics.Scale != m {
		c.metrics = captureLineageMetrics()
	}

	c.publish()

	if c.s.Workbooks != nil {
		c.s.Workbooks.tables.loader.Refresh()
	}
}

// drop forgets what was built: nothing is visible, or lineage is off.
func (c *lineageCtl) drop() {
	c.pipe.SetRequest(nil)
	c.pipe.Drop()
	c.worker.Bump()
	c.tracker.Stop()
	c.shown = lineageview.Shown{}
	c.tab.clear()
}

// follow points lineage at the editor's document (key: Workspace.DocKey).
func (c *lineageCtl) follow(doc string) {
	if doc == c.doc {
		return
	}

	if c.doc != "" {
		c.tab.capture(c.tabViews.Get(c.doc))
	}

	c.doc = doc
	c.gen++
	c.worker.Bump()
	c.tracker.Stop()
	c.shown = lineageview.Shown{}
	c.tab.clear()
	c.publish()
}

// publish sends the current request: the document, the direction, the
// fonts and copies of the visible surfaces' views.
func (c *lineageCtl) publish() {
	if !c.visible {
		c.pipe.SetRequest(nil)

		return
	}

	c.pipe.SetRequest(&lineageview.Request{
		Gen: c.gen, Doc: c.doc, Dir: c.dir, Metrics: c.metrics,
		Tab: c.tabViews.Get(c.doc).Clone(),
	})
}

// apply shows a result (main thread). A result for another document, or
// from before the document changed, is dropped.
func (c *lineageCtl) apply(res *lineageview.Result) {
	if res.Gen != c.gen || res.Doc != c.doc || !c.visible {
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

	if c.shown.Scene == res.Scene && res.Tab != nil {
		c.tab.show(res.Scene, res.Tab, c.tabViews.Get(c.doc))
	}

	c.tab.chrome(c.shown)

	d := time.Since(t0)
	c.stats.Applies++
	c.stats.Apply, c.stats.MaxApply = d, max(c.stats.MaxApply, d)
}

// staleChanged redraws after the stale timer greyed the graph.
func (c *lineageCtl) staleChanged() {
	c.shown = c.tracker.Shown()
	c.tab.chrome(c.shown)
}

// toggle expands or collapses a box in pane's view, without a rebuild.
func (c *lineageCtl) toggle(p *LineagePane, key uint64) {
	if p.scene == nil {
		return
	}

	c.tabViews.Get(c.doc).Toggle(p.scene, key)
	c.publish()
	c.relayout(p)
}

// setExpanded expands (all) or collapses every box in pane's view.
func (c *lineageCtl) setExpanded(p *LineagePane, all bool) {
	if p.scene == nil {
		return
	}

	v := c.tabViews.Get(c.doc)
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
	c.relayout(c.tab)
}

// relayout lays pane's scene out again for its view on the worker.
func (c *lineageCtl) relayout(p *LineagePane) {
	sc := p.scene
	if sc == nil {
		return
	}

	v, dir, m, gen := c.tabViews.Get(c.doc).Clone(), c.dir, c.metrics, c.gen

	c.worker.Submit(func() func() {
		t0 := time.Now()

		lay, err := c.pipe.Relayout(sc, v, dir, m)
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
			p.setLayout(&lay, c.tabViews.Get(c.doc))
		}
	})
}

// rescale measures the fonts again at the new interface size and lays
// the graph out again.
func (c *lineageCtl) rescale() {
	if !c.visible {
		return
	}

	c.metrics = captureLineageMetrics()
	c.publish()
	c.relayout(c.tab)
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

// LineageShown is what the Lineage tab shows (smoke checks).
func (s *Shell) LineageShown() lineageview.Shown { return s.lineage.shown }
