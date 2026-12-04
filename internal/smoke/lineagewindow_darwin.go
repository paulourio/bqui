//go:build darwin

package smoke

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// lineageWindowResult captures the lineage window.
type lineageWindowResult struct {
	TabNodes, WinNodes int
	Windows            int // windows after a second press
	Key                bool
	TabDir, WinDir     dag.Dir
	Saved              string
	// NamesFull and NamesShort: both panes drew FullTitle under Full ID,
	// then events under Name; SavedNames is the key saved for Full ID.
	NamesFull, NamesShort bool
	FullTitle, SavedNames string
	MagBefore, MagAfter   float64
	AnchorMoved           float64 // the anchor's screen offset change after an edit
	AnchorDetail          string
	TitleBefore, Title    string
	// Followed: the window's graph became the other query's (it names
	// other.table1 and no longer prod.events).
	Followed bool
	Leaks    lineageLeakResult
	Closed   bool
	Err      string
}

// lineageWindowFlow opens the lineage window on lineageScript and checks
// that it follows the editor window, shares the direction, keeps its
// zoom and anchor across an edit, and closes with the switch.
func lineageWindowFlow(s *ui.Shell, dir string) lineageWindowResult {
	var r lineageWindowResult

	orig, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	lib := s.Workspace.Library()

	q, err := lib.CreateQuery(orig.Workbook, lineageScript)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	other, err := lib.CreateQuery(orig.Workbook, "SELECT id FROM other.table1;\n")
	if err != nil {
		r.Err = err.Error()

		return r
	}

	defer onMain(func() {
		if w := s.LineageWindowID(); w != objc.Nil {
			objc.Msg(w, "close")
		}

		s.SelectTab(ui.TabResults)
		s.OpenLibraryQuery(orig.Path)
	})

	onMain(func() {
		s.OpenLibraryQuery(q.Path)
		s.ShowBottomTab(ui.TabLineage)
		s.OpenLineageWindow()
	})

	if !waitMain(loadTimeout, func() bool {
		w := s.LineageWindow()

		return w != nil && w.Scene() != nil && s.Lineage().Scene() != nil
	}) {
		r.Err = "the window drew no graph"

		return r
	}

	lineageWindowOpen(s, &r)
	lineageWindowDirection(s, &r)
	lineageWindowNames(s, &r)
	lineageWindowZoom(s, &r)
	lineageWindowFollow(s, other.Path, q.Path, &r)
	r.Leaks = lineageLeaks(s)
	lineageWindowOff(s, dir, &r)

	return r
}

func lineageWindowOpen(s *ui.Shell, r *lineageWindowResult) {
	onMain(func() {
		r.TabNodes, r.WinNodes = s.Lineage().Scene().Len(), s.LineageWindow().Scene().Len()
		first := s.LineageWindowID()
		s.OpenLineageWindow()

		if s.LineageWindowID() == first {
			r.Windows = 1
		}

		r.Key = objc.Send[bool](first, "isKeyWindow") || objc.Send[bool](first, "isVisible")
	})
}

func lineageWindowDirection(s *ui.Shell, r *lineageWindowResult) {
	// Top to bottom is the default: switch to left to right and back.
	onMain(func() { s.SetLineageDir(dag.LeftToRight) })
	waitMain(loadTimeout, func() bool {
		t, w := s.Lineage().Layout(), s.LineageWindow().Layout()

		return t != nil && w != nil && t.Dir == dag.LeftToRight && w.Dir == dag.LeftToRight
	})
	onMain(func() {
		r.TabDir, r.WinDir = s.Lineage().Layout().Dir, s.LineageWindow().Layout().Dir
		r.Saved = s.SavedLineageLayout()
		s.SetLineageDir(dag.TopToBottom)
	})
	waitMain(loadTimeout, func() bool { return s.LineageWindow().Layout().Dir == dag.TopToBottom })
}

// lineageWindowNames switches table names to Full ID and back to Name,
// the default: both panes draw prod.events with the billing project in
// front, then as events.
func lineageWindowNames(s *ui.Shell, r *lineageWindowResult) {
	onMain(func() {
		r.FullTitle = "prod.events"
		if p := s.BillingProject(); p != "" {
			r.FullTitle = p + "." + r.FullTitle
		}
	})

	shows := func(nm lineageview.Names, title string) bool {
		for _, p := range []*ui.LineagePane{s.Lineage(), s.LineageWindow()} {
			if p.Scene() == nil || p.Layout() == nil || p.Names() != nm || !slices.Contains(sceneTitlesIn(p.Scene(), nm), title) {
				return false
			}
		}

		return true
	}

	onMain(func() { s.SetLineageNames(lineageview.NameFull) })
	r.NamesFull = waitMain(loadTimeout, func() bool { return shows(lineageview.NameFull, r.FullTitle) })

	onMain(func() {
		r.SavedNames = s.SavedLineageNames()
		s.SetLineageNames(lineageview.NameOnly)
	})
	r.NamesShort = waitMain(loadTimeout, func() bool { return shows(lineageview.NameOnly, "events") })
}

// lineageWindowZoom zooms the window to 1.5×, scrolls a node into view
// and edits the SQL: the zoom stays and the node keeps its place.
func lineageWindowZoom(s *ui.Shell, r *lineageWindowResult) {
	var (
		key    uint64
		before dag.Point
		gen    int
	)

	onScreen := func(p *ui.LineagePane, k uint64) (dag.Point, bool) {
		sc, lay := p.Scene(), p.Layout()
		if sc == nil || lay == nil {
			return dag.Point{}, false
		}

		i := sc.Index(k)
		if i < 0 {
			return dag.Point{}, false
		}

		vis := objc.Send[appkit.Rect](p.Scroll, "documentVisibleRect")

		return dag.Point{X: lay.Rects[i].X - vis.Origin.X, Y: lay.Rects[i].Y - vis.Origin.Y}, true
	}

	onMain(func() {
		p := s.LineageWindow()
		objc.Msg(p.Scroll, "setMagnification:", 1.5)

		sc, lay := p.Scene(), p.Layout()
		i := sceneElem(sc, "agg #2")

		if i >= 0 {
			key = sc.Key(i)
			// Within the drawing: scrollToPoint does not clamp, and the
			// pane does (lineageview.Restore).
			vis := objc.Send[appkit.Rect](p.Scroll, "documentVisibleRect").Size
			appkit.ScrollDocumentTo(p.Scroll, appkit.Point{
				X: max(min(lay.Rects[i].X-20, lay.Width-vis.Width), 0),
				Y: max(min(lay.Rects[i].Y-20, lay.Height-vis.Height), 0),
			})
			before, _ = onScreen(p, key)
		}

		r.MagBefore = objc.Send[float64](p.Scroll, "magnification")
		gen = s.LineageStats().Applies
		s.Editor.AppendText("-- x\n")
	})

	waitMain(loadTimeout, func() bool { return s.LineageStats().Applies > gen })

	onMain(func() {
		p := s.LineageWindow()
		r.MagAfter = objc.Send[float64](p.Scroll, "magnification")

		after, ok := onScreen(p, key)
		if ok && key != 0 {
			r.AnchorMoved = math.Hypot(after.X-before.X, after.Y-before.Y)
		} else {
			r.AnchorMoved = math.Inf(1)
		}

		vis := objc.Send[appkit.Rect](p.Scroll, "documentVisibleRect")
		r.AnchorDetail = fmt.Sprintf("key %x on screen %v → %v (found %v); visible now %v; %d applies",
			key, before, after, ok, vis, s.LineageStats().Applies-gen)
	})
}

func lineageWindowFollow(s *ui.Shell, other, back string, r *lineageWindowResult) {
	onMain(func() {
		r.TitleBefore = objc.GoString(objc.Msg(s.LineageWindowID(), "title"))
		s.OpenLibraryQuery(other)
	})
	r.Followed = waitMain(loadTimeout, func() bool {
		sc := s.LineageWindow().Scene()

		return sc != nil && sceneElem(sc, "other.table1") >= 0 && sceneElem(sc, "prod.events") < 0
	})
	onMain(func() {
		r.Title = objc.GoString(objc.Msg(s.LineageWindowID(), "title"))
		s.OpenLibraryQuery(back)
	})
}

func lineageWindowOff(s *ui.Shell, dir string, r *lineageWindowResult) {
	user := filepath.Join(dir, "state", bqconfig.FileName)
	old, readErr := os.ReadFile(user)

	if err := os.WriteFile(user, []byte(string(old)+"\n[ui.lineage]\nenabled = false\n"), filePerm); err != nil { //nolint:gosec // the smoke run's own settings file
		r.Err = err.Error()

		return
	}

	onMain(func() {
		s.ApplyUserSettings()
		r.Closed = s.LineageWindowID() == objc.Nil
	})

	if readErr == nil {
		_ = os.WriteFile(user, old, filePerm) //nolint:gosec // the smoke run's own settings file
	} else {
		_ = os.Remove(user)
	}

	onMain(s.ApplyUserSettings)
}

func lineageWindowChecks(rep *Report, r lineageWindowResult) {
	rep.check("lineage-window-open", r.Err == "" && r.WinNodes == r.TabNodes && r.WinNodes > 0 && r.Windows == 1 && r.Key,
		"window %d nodes, tab %d; one window after a second press %v, shown %v %s", r.WinNodes, r.TabNodes, r.Windows == 1, r.Key, r.Err)
	rep.check("lineage-window-direction", r.TabDir == dag.LeftToRight && r.WinDir == dag.LeftToRight && r.Saved == "left-to-right",
		"tab %v, window %v, saved %q", r.TabDir, r.WinDir, r.Saved)
	rep.check("lineage-window-names", r.NamesFull && r.NamesShort && r.SavedNames == lineageview.NamesKeyFull,
		"both panes drew %q under Full ID %v, events under Name %v; saved %q", r.FullTitle, r.NamesFull, r.NamesShort, r.SavedNames)
	rep.check("lineage-window-zoom", math.Abs(r.MagAfter-1.5) < 0.01 && math.Abs(r.MagBefore-1.5) < 0.01 && r.AnchorMoved <= 1,
		"magnification %v → %v; the anchor moved %.2f pt on screen: %s", r.MagBefore, r.MagAfter, r.AnchorMoved, r.AnchorDetail)
	rep.check("lineage-window-follow", r.Followed && r.Title != r.TitleBefore && strings.HasPrefix(r.Title, "Lineage — "),
		"the graph followed to the other query %v; title %q → %q", r.Followed, r.TitleBefore, r.Title)
	lineageLeakChecks(rep, r.Leaks)
	rep.check("lineage-window-off", r.Closed, "the window closed when lineage was switched off: %v", r.Closed)
}
