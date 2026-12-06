//go:build darwin

package ui

import (
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// Menu implements appkit.CanvasMenuHandler: a node's commands over a
// node, the canvas's elsewhere (docs/lineage.md, Interaction).
func (p *LineagePane) Menu(at appkit.Point) []appkit.MenuItem {
	if p.scene == nil || p.lay == nil {
		return nil
	}

	if i := p.lay.Hit(dag.Point{X: at.X, Y: at.Y}); i >= 0 {
		if items := p.nodeMenu(i); len(items) > 0 {
			return items
		}
	}

	return p.canvasMenu()
}

// nodeMenu is element i's menu: Copy Name (a table's full ID) on tables
// and variables, Preview on tables, Go to Source, and Expand or Collapse
// on boxes.
func (p *LineagePane) nodeMenu(i int32) []appkit.MenuItem {
	sc := p.scene
	n := sc.Node(i)

	var items []appkit.MenuItem

	if n != nil && (n.Kind == lineage.KindTable || n.Kind == lineage.KindTemp || n.Kind == lineage.KindVar) {
		name := sc.FullName(i)
		items = append(items,
			appkit.MenuItem{Title: "Copy Name", Symbol: copyIcon.Symbol, Run: func() { appkit.CopyToPasteboard(name) }})

		if n.Kind != lineage.KindVar {
			items = append(items, p.previewItem(n, name))
		}
	}

	if pos, ok := sc.Pos(i); ok {
		items = append(items, appkit.MenuItem{
			Title: "Go to Source", Symbol: "arrow.right.doc.on.clipboard",
			Run: func() { p.ctl.s.Editor.GoTo(int(pos.Line), int(pos.Column)) }, Disabled: p.shown.Stale,
		})
	}

	if sc.IsBox(i) {
		key := sc.Key(i)
		title, symbol := "Expand", "chevron.right"

		if p.lay.Visible(i) && !p.isCollapsed(i) {
			title, symbol = "Collapse", "chevron.down"
		}

		items = append(items, appkit.MenuItem{Title: title, Symbol: symbol, Run: func() { p.ctl.toggle(p, key) }})
	}

	return items
}

// previewItem previews a table node: a permanent table as the explorer
// does, a temp table from the open query's last run. Disabled for a
// table the explorer does not list.
func (p *LineagePane) previewItem(n *lineage.Node, name string) appkit.MenuItem {
	s := p.ctl.s
	it := appkit.MenuItem{Title: "Preview", Symbol: "eye"}

	if n.Kind == lineage.KindTemp {
		it.Run = func() { s.Workbooks.previewTemp(app.TempRef{Name: name}) }

		return it
	}

	parts := strings.Split(name, ".")
	if len(parts) == 2 {
		parts = append([]string{s.BillingProject()}, parts...)
	}

	if len(parts) == 3 {
		if info, ok := s.explorerObject(parts[0], parts[1], parts[2]); ok {
			it.Run = func() { s.Preview(info) }

			return it
		}
	}

	it.Run, it.Disabled = func() {}, true
	it.ToolTip = "The explorer does not list " + name

	return it
}

// canvasMenu is the canvas's menu.
func (p *LineagePane) canvasMenu() []appkit.MenuItem {
	c := p.ctl
	dir := func(d dag.Dir) func() bool { return func() bool { return c.dir == d } }
	names := func(nm lineageview.Names) func() bool { return func() bool { return c.names == nm } }

	return []appkit.MenuItem{
		{Title: "Expand All", Symbol: "rectangle.expand.vertical", Run: func() { c.setExpanded(p, true) }},
		{Title: "Collapse All", Symbol: "rectangle.compress.vertical", Run: func() { c.setExpanded(p, false) }},
		{Title: "Layout", Symbol: "arrow.triangle.branch", Submenu: &appkit.Menu{Items: []appkit.MenuItem{
			{Title: "Left to Right", Run: func() { c.s.setLineageDir(dag.LeftToRight) }, Checked: dir(dag.LeftToRight)},
			{Title: "Top to Bottom", Run: func() { c.s.setLineageDir(dag.TopToBottom) }, Checked: dir(dag.TopToBottom)},
		}}},
		{Title: "Names", Symbol: "textformat", Submenu: &appkit.Menu{Items: []appkit.MenuItem{
			{Title: "Name", Run: func() { c.s.setLineageNames(lineageview.NameOnly) }, Checked: names(lineageview.NameOnly)},
			{Title: "Dataset and Name", Run: func() { c.s.setLineageNames(lineageview.NameDataset) }, Checked: names(lineageview.NameDataset)},
			{Title: "Full ID", Run: func() { c.s.setLineageNames(lineageview.NameFull) }, Checked: names(lineageview.NameFull)},
		}}},
		{Title: "Zoom to Fit", Symbol: "arrow.up.left.and.down.right.magnifyingglass", Run: p.zoomToFit},
		{},
		{Title: graphCopyTitle, Symbol: copyIcon.Symbol, Run: p.CopyImage},
	}
}

// zoomToFit magnifies the canvas so the whole graph shows, within the
// zoom bounds.
func (p *LineagePane) zoomToFit() {
	if p.lay == nil || p.lay.Width <= 0 || p.lay.Height <= 0 {
		return
	}

	frame := appkit.ViewBounds(p.Scroll).Size
	mag := min(frame.Width/p.lay.Width, frame.Height/p.lay.Height)
	mag = max(lineageMinZoom, min(lineageMaxZoom, mag))

	objc.Msg(p.Scroll, "setMagnification:", mag)
	p.fit()
	appkit.ScrollDocumentTo(p.Scroll, appkit.Point{})
	p.minimap.update()
}

// MouseMoved implements appkit.CanvasHoverHandler: the full label of the
// element under the pointer as the canvas's tooltip.
func (p *LineagePane) MouseMoved(at appkit.Point) {
	tip := ""

	if p.scene != nil && p.lay != nil {
		if i := p.lay.Hit(dag.Point{X: at.X, Y: at.Y}); i >= 0 {
			tip = p.scene.Tooltip(i)
		}
	}

	if tip != p.tip {
		p.tip = tip
		appkit.SetToolTip(p.Canvas, tip)
	}
}

// MouseExited implements appkit.CanvasHoverHandler.
func (p *LineagePane) MouseExited() {
	if p.tip != "" {
		p.tip = ""
		appkit.SetToolTip(p.Canvas, "")
	}
}

// lineageDirFor is a window's direction at launch: the one its layout
// saved, else the one the app's other windows use (a new window), else
// lineageview.DefaultDir (top to bottom). The direction is app-wide, so the first saved one is
// kept for the windows that follow.
func (s *Shell) lineageDirFor(saved string) dag.Dir {
	if saved != "" {
		dir := lineageview.ParseDir(saved)
		if !s.lineageDirSet {
			s.lineageDir, s.lineageDirSet = dir, true
		}

		return dir
	}

	if s.lineageDirSet {
		return s.lineageDir
	}

	return lineageview.DefaultDir
}

// setLineageDir lays every window's lineage out in direction dir and
// saves it with each window's layout.
func (s *Shell) setLineageDir(dir dag.Dir) {
	s.lineageDir, s.lineageDirSet = dir, true

	for _, w := range s.windows {
		w.lineage.setDir(dir)
		w.updateUI(func(u *store.UIState) { u.LineageLayout = lineageview.DirName(dir) })
	}
}

// lineageNamesFor is a window's table name detail at launch, chosen as
// lineageDirFor chooses the direction.
func (s *Shell) lineageNamesFor(saved string) lineageview.Names {
	if saved != "" {
		nm := lineageview.ParseNames(saved)
		if !s.lineageNamesSet {
			s.lineageNames, s.lineageNamesSet = nm, true
		}

		return nm
	}

	if s.lineageNamesSet {
		return s.lineageNames
	}

	return lineageview.DefaultNames
}

// setLineageNames shows table names in detail nm in every window's
// lineage and saves it with each window's layout.
func (s *Shell) setLineageNames(nm lineageview.Names) {
	s.lineageNames, s.lineageNamesSet = nm, true

	for _, w := range s.windows {
		w.lineage.setNames(nm)
		w.updateUI(func(u *store.UIState) { u.LineageNames = lineageview.NamesKey(nm) })
	}
}
