//go:build darwin

package ui

import (
	"math"
	"strings"
	"testing"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/theme"
)

// flaggedPlan has a hot stage flagged "% of slot time", an idle stage
// flagged for compute skew and an unflagged stage reading both.
func flaggedPlan(t *testing.T) *plan.Plan {
	t.Helper()

	pl := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{
			{Id: 0, Name: "S00: Input", SlotMs: 9000, RecordsWritten: 100},
			{Id: 1, Name: "S01: Input", SlotMs: 30, ComputeMsAvg: 100, ComputeMsMax: 1000, RecordsWritten: 10},
			{Id: 2, Name: "S02: Output", SlotMs: 5, InputStages: []int64{0, 1}, RecordsWritten: 1},
		},
	}}})

	if pl == nil {
		t.Fatal("no plan")
	}

	flags := map[int64]string{}
	for _, st := range pl.Stages {
		flags[st.ID] = strings.Join(pl.Flags(st), "; ")
	}

	if !strings.Contains(flags[0], "% of slot time") || !strings.Contains(flags[1], "compute skew") || flags[2] != "" {
		t.Fatalf("fixture flags %v", flags)
	}

	return pl
}

// TestGraphInksBothAppearances checks, in light and in dark, that the
// node colours resolve for the view's appearance and that the flag and
// title of every flagged stage read at 4.5:1 or more on the fill.
func TestGraphInksBothAppearances(t *testing.T) {
	pl := flaggedPlan(t)

	onMain(t, func() {
		g := newGraphPane(nil, nil, nil)
		keepView(g.View)
		g.SetPlan(pl)

		for _, look := range []struct {
			name string
			dark bool
		}{{appearanceAqua, false}, {appearanceDarkAqua, true}} {
			objc.Msg(g.View, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String(look.name)))

			appkit.DrawAs(g.Canvas, func() {
				r, gr, b, _, ok := appkit.ResolveRGBA(appkit.SystemColor("controlBackgroundColor"))
				if !ok {
					t.Fatalf("%s: controlBackgroundColor does not resolve", look.name)
				}

				if lum := (r + gr + b) / 3; (lum < 0.5) != look.dark {
					t.Errorf("%s: base resolves to %.2f %.2f %.2f", look.name, r, gr, b)
				}

				for _, st := range pl.Stages {
					if len(pl.Flags(st)) == 0 {
						continue
					}

					fill, title, flag, ok := g.NodeInks(st.ID)
					if !ok {
						t.Fatalf("%s: no inks for stage %d", look.name, st.ID)
					}

					if c := colorscale.Contrast(flag, 1, fill); c < graphTextContrast-1e-9 {
						t.Errorf("%s stage %d: flag contrast %.2f", look.name, st.ID, c)
					}

					if c := colorscale.Contrast(title, 1, fill); c < graphTextContrast-1e-9 {
						t.Errorf("%s stage %d: title contrast %.2f", look.name, st.ID, c)
					}
				}
			})
		}
	})
}

// TestGraphFollowsUISize checks that the graph lays out at the interface
// size when it gets a plan, and moves with a live size change.
func TestGraphFollowsUISize(t *testing.T) {
	pl := flaggedPlan(t)

	onMain(t, func() {
		t.Cleanup(func() { onMain(t, func() { appkit.SetUIFontSize(theme.DefaultUIFontSize) }) })

		near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
		frame := func(g *GraphPane) appkit.Size { return objc.Send[appkit.Rect](g.Canvas, "frame").Size }

		appkit.SetUIFontSize(18)

		g := newGraphPane(nil, nil, nil)
		keepView(g.View)
		g.SetPlan(pl)

		l := g.Layout()
		if want := plan.NodeWidth * 18 / theme.DefaultUIFontSize; !near(l.NodeW, want) {
			t.Errorf("node width at 18 pt = %v, want %v", l.NodeW, want)
		}

		if f := frame(g); !near(f.Width, l.Width) || !near(f.Height, l.Height) {
			t.Errorf("canvas %v×%v, layout %v×%v", f.Width, f.Height, l.Width, l.Height)
		}

		appkit.SetUIFontSize(theme.DefaultUIFontSize)
		appkit.RescaleView(g.View, theme.DefaultUIFontSize/18)

		l = g.Layout()
		if !near(l.NodeW, plan.NodeWidth) || !near(l.NodeH, plan.NodeHeight) {
			t.Errorf("node size back at the default = %v×%v, want %v×%v", l.NodeW, l.NodeH, plan.NodeWidth, plan.NodeHeight)
		}

		if f := frame(g); !near(f.Width, l.Width) || !near(f.Height, l.Height) {
			t.Errorf("canvas %v×%v after the change, layout %v×%v", f.Width, f.Height, l.Width, l.Height)
		}
	})
}

// TestGraphShrinkAtFarEdge scrolls the graph to its bottom-right corner
// at 18 pt and goes back to 13: the view stays inside the smaller graph,
// still at its far edge, and a click on the last stage selects it.
func TestGraphShrinkAtFarEdge(t *testing.T) {
	pl := flaggedPlan(t)

	onMain(t, func() {
		t.Cleanup(func() { onMain(t, func() { appkit.SetUIFontSize(theme.DefaultUIFontSize) }) })

		appkit.SetUIFontSize(18)

		g := newGraphPane(nil, nil, nil)
		win := appkit.NewWindow("graph-shrink", appkit.MakeRect(0, 0, 320, 220))
		appkit.AddFilling(objc.Msg(win, "contentView"), g.View, 0)
		objc.Msg(win, "layoutIfNeeded")

		defer objc.Msg(win, "close")

		g.SetPlan(pl)
		objc.Msg(win, "layoutIfNeeded")

		visible := func() appkit.Rect { return objc.Send[appkit.Rect](objc.Msg(g.Scroll, "contentView"), "bounds") }
		l, v := g.Layout(), visible()

		if l.Width <= v.Size.Width || l.Height <= v.Size.Height {
			t.Fatalf("graph %v×%v fits the view %v×%v: nothing to scroll", l.Width, l.Height, v.Size.Width, v.Size.Height)
		}

		appkit.ScrollDocumentTo(g.Scroll, appkit.Point{X: l.Width - v.Size.Width, Y: l.Height - v.Size.Height})

		appkit.SetUIFontSize(theme.DefaultUIFontSize)
		appkit.RescaleView(g.View, theme.DefaultUIFontSize/18)
		objc.Msg(win, "layoutIfNeeded")

		l, v = g.Layout(), visible()
		const slack = 0.5

		if v.Origin.X < -slack || v.Origin.Y < -slack ||
			v.Origin.X+v.Size.Width > l.Width+slack || v.Origin.Y+v.Size.Height > l.Height+slack {
			t.Errorf("view %+v past the %v×%v graph", v, l.Width, l.Height)
		}

		if far := (appkit.Point{X: max(l.Width-v.Size.Width, 0), Y: max(l.Height-v.Size.Height, 0)}); math.Abs(v.Origin.X-far.X) > slack || math.Abs(v.Origin.Y-far.Y) > slack {
			t.Errorf("view origin %+v, want the far edge %+v", v.Origin, far)
		}

		last := pl.Stages[len(pl.Stages)-1].ID
		if g.SelectStage(last); g.selected != last {
			t.Errorf("a click on the last stage selected %d, want %d", g.selected, last)
		}
	})
}

// slotPlan is a chain of stages 0, 1, … with the given slot times.
func slotPlan(t *testing.T, slots ...int64) *plan.Plan {
	t.Helper()

	stages := make([]*bigquery.ExplainQueryStage, len(slots))
	for i, ms := range slots {
		stages[i] = &bigquery.ExplainQueryStage{Id: int64(i), Name: "S", SlotMs: ms}
		if i > 0 {
			stages[i].InputStages = []int64{int64(i - 1)}
		}
	}

	pl := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: stages}}})
	if pl == nil {
		t.Fatal("no plan")
	}

	return pl
}

// TestGraphNewPlanFreshInks shows a plan, then another whose stages
// reuse its IDs (BigQuery numbers every job's stages from 0, and a
// running job's plan is replaced on each poll) with other slot times:
// the graph draws the new shares, not the inks kept for the old plan.
func TestGraphNewPlanFreshInks(t *testing.T) {
	hot, idle := slotPlan(t, 9000, 30, 5), slotPlan(t, 5, 30, 9000)

	onMain(t, func() {
		g := newGraphPane(nil, nil, nil)
		keepView(g.View)

		var before, after, want colorscale.RGB

		g.SetPlan(hot)
		appkit.DrawAs(g.Canvas, func() { before, _, _, _ = g.NodeInks(0) })

		g.SetPlan(idle)
		appkit.DrawAs(g.Canvas, func() {
			after, _, _, _ = g.NodeInks(0)
			want = g.palette().node(plan.ShareOf(5, 9000)).Fill
		})

		if after != want || after == before {
			t.Errorf("stage 0 after the new plan: fill %v, want %v (the old plan's was %v)", after, want, before)
		}
	})
}

// bigPlan is a job plan of n chained stages.
func bigPlan(t *testing.T, n int) *plan.Plan {
	t.Helper()

	stages := make([]*bigquery.ExplainQueryStage, n)
	for i := range stages {
		stages[i] = &bigquery.ExplainQueryStage{Id: int64(i), Name: "S"}
		if i > 0 {
			stages[i].InputStages = []int64{int64(i - 1)}
		}
	}

	pl := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: stages}}})
	if pl == nil {
		t.Fatal("no plan")
	}

	return pl
}

// Past the layout's node cap the graph says how many stages it shows;
// at the cap (the control) it says nothing.
func TestGraphDropNote(t *testing.T) {
	over, at := bigPlan(t, dag.MaxNodes+1), bigPlan(t, dag.MaxNodes)

	onMain(t, func() {
		g := newGraphPane(nil, nil, nil)

		g.SetPlan(over)

		if got, want := g.DropNote(), "Showing 2,000 of 2,001 stages"; got != want || g.Nodes() != dag.MaxNodes {
			t.Errorf("over the cap: note %q, %d nodes; want %q, %d", got, g.Nodes(), want, dag.MaxNodes)
		}

		g.SetPlan(at)

		if got := g.DropNote(); got != "" || g.Nodes() != dag.MaxNodes {
			t.Errorf("at the cap: note %q, %d nodes", got, g.Nodes())
		}
	})
}
