//go:build darwin

package smoke

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/ui"
)

// graphViewResult is what the Exec Graph showed for the fake plan
// (internal/app/fixtures/plan.job.json): data sources, record counts,
// Highlight by, call pills and how its canvas fills the view.
type graphViewResult struct {
	Err string
	// Tables lists the data sources as "name@stage"; TablesAbove reports
	// that each sits one layer above its reader.
	Tables      []string
	TablesAbove bool
	// Records are the record counts under S00's table, S00, S09's table
	// and S0D ("" for none).
	RecS00Table, RecS00, RecS09Table, RecS0D string
	TableTip                                 string
	// Highlight: the metric after choosing Shuffle output; whether S00
	// is the hottest then; under Spilled every fill and minimap fill is
	// the idle one.
	ShuffleMetric         plan.Metric
	ShuffleHottest        bool
	SpilledIdle, MapIdle  bool
	SpilledNote           string
	S03Pills, PillNote    string
	PillMarked, PillClear bool
	Calling               []int64
	// Centring and background, as lineage-centred and
	// lineage-background-menu check the Lineage tab.
	Off                      float64
	Fits                     bool
	Zoom                     float64 // the zoom the centring was checked at
	BackgroundHit, HitCanvas bool
	BackgroundMenu           []string
	// S0D below the fold at graphViewDeep.
	LastHidden, LastPainted bool
	Shot                    string
}

// Magnifications of the canvas checks: one where the fixture's graph is
// narrower than the tab, one where S0D is below the fold.
const (
	graphViewZoom = 0.5
	graphViewDeep = 2.0
	graphViewShot = 0.8 // the screenshot's: several layers in view
)

func graphViewFlow(s *ui.Shell, dir string) graphViewResult {
	var r graphViewResult

	onMain(func() {
		s.SelectTab(ui.TabGraph)
		layoutWindow(s.Window)

		if s.Graph.Plan() == nil {
			r.Err = "no plan in the graph"
		}
	})

	if r.Err != "" {
		return r
	}

	onMain(func() { graphTables(s.Graph, &r) })
	onMain(func() { graphHighlight(s.Graph, &r) })
	graphPills(s, &r)
	onMain(func() { graphCanvas(s.Graph, &r) })

	onMain(func() {
		g := s.Graph
		objc.Msg(g.Scroll, "setMagnification:", graphViewShot)
		layoutWindow(s.Window)
		appkit.ScrollDocumentTo(g.Scroll, appkit.Point{})
		g.SelectStage(3)
		g.PickCall("COUNT")
	})
	time.Sleep(settleDelay)
	onMain(func() {
		g := s.Graph
		layoutWindow(s.Window)

		r.Shot = "pane-exec-graph.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		g.PickCall("")
		s.SelectTab(ui.TabResults)
	})

	return r
}

func graphTables(g *ui.GraphPane, r *graphViewResult) {
	l := g.Layout()
	r.TablesAbove = len(l.Tables) > 0

	for _, n := range l.Nodes {
		if n.Table < 0 {
			continue
		}

		t := l.Tables[n.Table]
		r.Tables = append(r.Tables, t.Name+"@"+itoaSmoke(int(t.Stage)))

		if reader := l.Nodes[t.Stage]; reader == nil || n.Layer != reader.Layer-1 {
			r.TablesAbove = false
		}

		if t.Stage == 9 {
			r.TableTip = g.TipAt(appkit.Point{X: n.X + n.W/2, Y: n.Y + n.H/2})
		}
	}

	slices.Sort(r.Tables)

	label := func(id int64) string {
		for _, lb := range g.EdgeLabels() {
			if lb.ID == id {
				return lb.Text
			}
		}

		return ""
	}

	for _, n := range l.Nodes {
		if n.Table >= 0 {
			switch l.Tables[n.Table].Stage {
			case 0:
				r.RecS00Table = label(n.ID)
			case 9:
				r.RecS09Table = label(n.ID)
			}
		}
	}

	r.RecS00, r.RecS0D = label(0), label(13)
}

func itoaSmoke(v int) string {
	if v == 0 {
		return "0"
	}

	var b []byte
	for ; v > 0; v /= 10 {
		b = append([]byte{byte('0' + v%10)}, b...)
	}

	return string(b)
}

// graphHighlight picks Shuffle output and Spilled to disk through the
// pop-up's menu, checks the fills, and goes back to Slot time.
func graphHighlight(g *ui.GraphPane, r *graphViewResult) {
	pick := func(m plan.Metric) { appkit.ChoosePopUpItem(g.Highlight(), slices.Index(plan.Metrics, m)) }

	pick(plan.MetricShuffle)
	r.ShuffleMetric = g.Metric()

	var idle colorscale.RGB

	// S00 writes the most shuffle bytes and S0D about the least: S00's
	// drawn fill is the one furthest from S0D's.
	appkit.DrawAs(g.Canvas, func() {
		cool, _, _, _ := g.NodeInks(13)
		hot, _, _, _ := g.NodeInks(0)
		r.ShuffleHottest = hot != cool

		for _, st := range g.Plan().Stages {
			if f, _, _, _ := g.NodeInks(st.ID); st.ID != 0 && dist(f, cool) >= dist(hot, cool) {
				r.ShuffleHottest = false
			}
		}
	})

	pick(plan.MetricSpilled)
	appkit.DrawAs(g.Canvas, func() {
		idle, _, _, _ = g.NodeInks(13)
		r.SpilledIdle, r.MapIdle = true, true

		for _, st := range g.Plan().Stages {
			if f, _, _, _ := g.NodeInks(st.ID); f != idle {
				r.SpilledIdle = false
				r.SpilledNote = "S" + itoaSmoke(int(st.ID)) + " not idle"
			}

			if g.MinimapFill(st.ID) != idle {
				r.MapIdle = false
			}
		}
	})

	pick(plan.MetricSlot)
}

func dist(a, b colorscale.RGB) float64 {
	return math.Abs(a.R-b.R) + math.Abs(a.G-b.G) + math.Abs(a.B-b.B)
}

// graphPills clicks S03's COUNT pill, checks the note, the outlines and
// the inspector's marks, then clears through the note's button.
func graphPills(s *ui.Shell, r *graphViewResult) {
	onMain(func() {
		g := s.Graph
		s.ShowStage(g.Plan(), 3)

		var texts []string

		for _, p := range g.Pills() {
			if p.ID == 3 {
				texts = append(texts, p.Text)
			}
		}

		r.S03Pills = strings.Join(texts, ",")

		for _, p := range g.Pills() {
			if p.ID == 3 && p.Call == "COUNT" {
				g.MouseDown(appkit.Point{X: p.R.Origin.X + p.R.Size.Width/2, Y: p.R.Origin.Y + p.R.Size.Height/2})
			}
		}
	})
	time.Sleep(settleDelay)
	onMain(func() {
		g := s.Graph
		r.PillNote = g.CallNote()
		r.PillMarked = s.Inspector.MarkedCall() == "COUNT"

		for _, st := range g.Plan().Stages {
			if g.Calling(st.ID) {
				r.Calling = append(r.Calling, st.ID)
			}
		}

		b := g.CallClear()
		objc.Msg(b, "sendAction:to:", objc.Msg(b, "action"), objc.Msg(b, "target"))
	})
	time.Sleep(settleDelay)
	onMain(func() { r.PillClear = s.Graph.CallNote() == "" && s.Inspector.MarkedCall() == "" })
}

// graphCanvas checks the centring at graphViewZoom, or smaller when the
// graph is wider than its view at that zoom (beside the statement pane),
// the background past the graph, and S0D below the fold at graphViewDeep.
func graphCanvas(g *ui.GraphPane, r *graphViewResult) {
	l := g.Layout()
	frame := objc.Send[appkit.Rect](g.Scroll, "frame").Size.Width

	r.Zoom = graphViewZoom
	if l.Width > 0 && frame > 0 {
		r.Zoom = min(graphViewZoom, 0.9*frame/l.Width)
	}

	objc.Msg(g.Scroll, "setMagnification:", r.Zoom)

	clip := objc.Msg(g.Scroll, "contentView")
	view := objc.Send[appkit.Rect](clip, "bounds")
	mid := objc.Send[appkit.Point](clip, "convertPoint:fromView:", appkit.Point{X: l.Width / 2, Y: l.Height / 2}, g.Canvas)
	r.Off, r.Fits = mid.X-(view.Origin.X+view.Size.Width/2), l.Width < view.Size.Width

	for y := view.Origin.Y + 10; y < view.Origin.Y+view.Size.Height-10; y += 10 {
		at := appkit.Point{X: view.Origin.X + view.Size.Width - 24, Y: y}
		in := objc.Send[appkit.Point](g.Canvas, "convertPoint:fromView:", at, clip)

		if g.TipAt(in) != "" {
			continue
		}

		r.BackgroundHit = true
		inPane := objc.Send[appkit.Point](g.View, "convertPoint:fromView:", at, clip)
		r.HitCanvas = objc.Msg(g.Scroll, "hitTest:", inPane) == g.Canvas
		r.BackgroundMenu = enabledTitles(appkit.CanvasMenu(g.Canvas, in))

		break
	}

	objc.Msg(g.Scroll, "setMagnification:", graphViewDeep)
	appkit.ScrollDocumentTo(g.Scroll, appkit.Point{})

	last := l.Nodes[13]
	vis := objc.Send[appkit.Rect](g.Scroll, "documentVisibleRect")
	r.LastHidden = last.Y >= vis.Origin.Y+vis.Size.Height

	painted, err := appkit.ViewPaints(g.Canvas, appkit.MakeRect(last.X+2, last.Y+2, last.W-4, last.H-4))
	if err != nil {
		r.Err = err.Error()
	}

	r.LastPainted = painted
}

func graphViewChecks(rep *Report, r graphViewResult) {
	if r.Err != "" && len(r.Tables) == 0 {
		rep.check("graph-tables", false, "%s", r.Err)

		return
	}

	const shk = "bigquery-public-data.samples.shakespeare"

	rep.check("graph-tables", slices.Equal(r.Tables, []string{shk + "@0", shk + "@1", shk + "@9"}) && r.TablesAbove,
		"%q; each one layer above its reader %v", r.Tables, r.TablesAbove)
	rep.check("graph-records",
		r.RecS00Table == "164,656 records" && r.RecS00 == "164,656 records" && r.RecS09Table == "≈164,656 records" && r.RecS0D == "",
		"S00 table %q, S00 %q, S09 table %q, S0D %q", r.RecS00Table, r.RecS00, r.RecS09Table, r.RecS0D)
	rep.check("graph-table-tip", strings.HasPrefix(r.TableTip, shk) && strings.Contains(r.TableTip, "read by S09"), "%q", r.TableTip)
	rep.check("graph-highlight", r.ShuffleMetric == plan.MetricShuffle && r.ShuffleHottest && r.SpilledIdle && r.MapIdle,
		"metric %d; S00 hottest under shuffle %v; spilled: nodes idle %v, minimap idle %v %s",
		r.ShuffleMetric, r.ShuffleHottest, r.SpilledIdle, r.MapIdle, r.SpilledNote)
	rep.check("graph-pills",
		r.S03Pills == "COUNT" && strings.HasPrefix(r.PillNote, "Stages calling COUNT: S03") && slices.Contains(r.Calling, 3) &&
			r.PillMarked && r.PillClear,
		"S03 pills %q; note %q; outlined %v; inspector marks %v; cleared %v", r.S03Pills, r.PillNote, r.Calling, r.PillMarked, r.PillClear)
	rep.check("graph-centred", r.Fits && math.Abs(r.Off) <= 1, "at %.2f×, %.1f pt off the centre (fits %v)", r.Zoom, r.Off, r.Fits)
	rep.check("graph-background-menu", r.BackgroundHit && r.HitCanvas && slices.Contains(r.BackgroundMenu, "Copy Image"),
		"background point found %v; a click there reaches the canvas %v; its menu %q", r.BackgroundHit, r.HitCanvas, r.BackgroundMenu)
	rep.check("graph-below-fold", r.LastHidden && r.LastPainted, "at %.1f×, S0D out of view %v and painted offscreen %v %s",
		graphViewDeep, r.LastHidden, r.LastPainted, r.Err)
	rep.check("graph-screenshot", !strings.HasPrefix(r.Shot, "✕"), "%s", r.Shot)
}
