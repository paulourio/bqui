//go:build darwin

package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

func newChartShell(t *testing.T) *Shell {
	t.Helper()

	fake := &app.FakeBackend{}

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Error(err)

			return
		}
	})

	return s
}

// waitChart polls cond on the main thread for up to 20 s.
func waitChart(t *testing.T, what string, cond func() bool) {
	t.Helper()

	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var ok bool

		onMain(t, func() { ok = cond() })

		if ok {
			return
		}
	}

	t.Fatalf("timed out waiting for %s", what)
}

// renderView draws v into a bitmap, as a screenshot would: Draw runs with
// a graphics context and the pane records its layout.
func renderView(v objc.ID) {
	b := objc.Send[appkit.Rect](v, "bounds")
	rep := objc.Msg(v, "bitmapImageRepForCachingDisplayInRect:", b)
	objc.Msg(v, "cacheDisplayInRect:toBitmapImageRep:", b, rep)
}

func layoutShell(s *Shell) {
	cv := objc.Msg(s.Window, "contentView")
	objc.Msg(cv, "layoutSubtreeIfNeeded")
	renderView(s.Chart.Canvas)
}

// The automatic choice of the fake orders: created_at over total (the
// order_id column is an id, left out), a line; hover at a point's pixel
// lists the series with the chart's own value for that X.
func TestChartPaneAutomaticLineAndHover(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart

	onMain(t, func() {
		s.SelectTab(TabChart)
		s.RunSQL("SELECT order_id, created_at, customer, total FROM orders LIMIT 200")
	})
	waitChart(t, "the chart", func() bool { c, _ := p.Built(); return c != nil && !p.Running() })

	var (
		c   *chartdata.Chart
		h   ChartHover
		res chartdata.Resolved
	)

	onMain(t, func() {
		c, _ = p.Built()
		res = p.Resolved()
		layoutShell(s)

		x := c.Series[0].Points[100].X // the 101st hour
		l := p.layout
		p.MouseMoved(appkit.Point{X: l.xPos(c, x), Y: l.plot.Origin.Y + l.plot.Size.Height/2})
		h = p.Hover()
	})

	if !res.Auto || res.Picks.X != "created_at" || !slices.Equal(res.Picks.Y, []string{"total"}) || c.Kind != chartdata.Line {
		t.Fatalf("automatic picks %+v, kind %v", res.Picks, c.Kind)
	}

	if len(c.Series) != 1 || c.Rows.Charted != 200 {
		t.Fatalf("%d series, %d rows charted", len(c.Series), c.Rows.Charted)
	}

	if !h.Active || len(h.Rows) != 1 || h.Value != c.Series[0].Points[100].X {
		t.Fatalf("hover %+v", h)
	}

	for i := range c.Series {
		if want := c.FormatAt(i, h.Value); h.Rows[i] != want {
			t.Fatalf("row %d = %q, want %q", i, h.Rows[i], want)
		}
	}

	// Leaving the canvas clears the hover.
	onMain(t, func() { p.MouseExited(); h = p.Hover() })

	if h.Active {
		t.Fatal("hover kept after the pointer left")
	}
}

// A run started while a chart shows keeps it, interactive, with
// "Running…"; its first rows switch the chart; a failed run clears it
// and keeps the picks.
func TestChartPaneRunLifecycle(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart

	onMain(t, func() {
		s.SelectTab(TabChart)
		s.RunSQL("SELECT order_id, created_at, customer, total FROM orders LIMIT 50")
	})
	waitChart(t, "the first chart", func() bool { c, _ := p.Built(); return c != nil && !p.Running() })

	var (
		first   *chartdata.Chart
		gen     int
		running bool
	)

	onMain(t, func() {
		first, gen = p.Built()
		picks := p.resolved.Picks
		picks.Kind = chartdata.Bar
		picks.X = "customer.name"
		p.SetPicks(picks)
	})
	waitChart(t, "the bar chart", func() bool { c, g := p.Built(); return c != nil && g > gen && c.Kind == chartdata.Bar })

	onMain(t, func() {
		first, gen = p.Built()
		s.RunSQL("SELECT order_id, created_at, customer, total FROM orders LIMIT 80")

		c, g := p.Built()
		running = p.Running() && c == first && g == gen
	})

	if !running {
		t.Fatal("a new run did not keep the shown chart with Running…")
	}

	waitChart(t, "the new run's chart", func() bool { c, g := p.Built(); return g > gen && c != nil && c.Rows.Charted == 80 })

	onMain(t, func() { s.RunSQL("SELEC 1") })
	waitChart(t, "the failure", func() bool { m, _ := p.Message(); return m == chartFailed })

	onMain(t, func() {
		if c, _ := p.Built(); c != nil || p.Picks() == nil || p.Picks().Kind != chartdata.Bar {
			t.Errorf("after a failure: chart %v, picks %+v", c != nil, p.Picks())
		}
	})
}

// Picks naming a column the result lacks: no chart, the message names
// it, and Use Automatic Choice draws the automatic chart.
func TestChartPaneMissingX(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart

	onMain(t, func() {
		s.SelectTab(TabChart)
		s.RunSQL("SELECT order_id, created_at, customer, total FROM orders LIMIT 20")
	})
	waitChart(t, "the chart", func() bool { c, _ := p.Built(); return c != nil && !p.Running() })

	onMain(t, func() { p.SetPicks(chartdata.Picks{X: "day", Y: []string{"total"}}) })
	waitChart(t, "the no-chart message", func() bool { m, auto := p.Message(); return strings.Contains(m, "day") && auto })

	onMain(t, func() { p.UseAutomatic() })
	waitChart(t, "the automatic chart", func() bool { c, _ := p.Built(); return c != nil && p.Picks() == nil })
}

func TestChartTabName(t *testing.T) {
	if tab, _ := bottomTabFor("chart"); tab != TabChart || nameAt(bottomTabNames, TabChart) != "chart" || bottomTabLabels[TabChart] != "Chart" {
		t.Fatalf("chart tab %d, name %q, label %q", tab, nameAt(bottomTabNames, TabChart), bottomTabLabels[TabChart])
	}

	if tab, _ := bottomTabFor("plan"); tab != TabPlan {
		t.Fatal("saved names of the other tabs moved")
	}
}

// The context menu offers Copy Image, disabled without a chart, Legend,
// Number Format, and the three palettes with the current one checked;
// Show Values only on a heatmap.
func TestChartPaletteMenu(t *testing.T) {
	s := newChartShell(t)

	onMain(t, func() {
		items := s.Chart.Menu(appkit.Point{})
		titles := make([]string, 0, len(items))

		for _, it := range items {
			titles = append(titles, it.Title)
		}

		pal := menuAt(items, "Palette")
		if !slices.Equal(titles, []string{chartCopyTitle, "", "Chart Title…", "Legend", "Number Format", "Palette"}) || items[0].Enabled() ||
			pal.Submenu == nil || len(pal.Submenu.Items) != 3 {
			t.Errorf("menu %q", titles)

			return
		}

		pals := pal.Submenu.Items
		if !pals[0].Checked() || pals[1].Checked() {
			t.Error("Tableau 10 is not the checked default")

			return
		}

		pals[1].Run()

		if s.State.ChartPalette().Name() != "okabe-ito" || s.Chart.look.palette.Name() != "okabe-ito" {
			t.Errorf("palette %v, pane draws %v", s.State.ChartPalette(), s.Chart.look.palette)

			return
		}
	})
}

// While a new run has no rows yet, the pickers stay enabled and show the
// chart still drawn: no column reads "(missing)".
func TestChartPanePickersDuringARun(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart

	onMain(t, func() {
		s.SelectTab(TabChart)
		s.RunSQL("SELECT order_id, created_at, customer, total FROM orders LIMIT 50")
	})
	waitChart(t, "the chart", func() bool { c, _ := p.Built(); return c != nil && p.Settled() })

	onMain(t, func() {
		s.RunSQL("SELECT order_id, created_at, customer, total FROM orders LIMIT 60")

		if snap, _ := s.Results.Snapshot(); snap.Grid != nil || !p.Running() {
			t.Error("the run already has rows: the check needs the phase before them")

			return
		}

		for _, b := range []objc.ID{p.tb.X, p.tb.Y, p.tb.Agg, p.tb.Sort} {
			if !objc.Send[bool](b, "isEnabled") {
				t.Errorf("picker %v disabled while the chart shows", appkit.PopUpTitles(b))
			}

			for _, title := range appkit.PopUpTitles(b) {
				if strings.Contains(title, "(missing)") {
					t.Errorf("item %q while the new run has no rows", title)
				}
			}
		}
	})
}

// The pickers' menus are rebuilt only when what they show changes, and
// not while the tab is hidden (once more when it shows).
func TestChartPaneMenusRebuildOnChange(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart

	onMain(t, func() {
		s.SelectTab(TabChart)
		s.RunSQL("SELECT order_id, created_at, customer, total FROM orders LIMIT 50")
	})
	waitChart(t, "the chart", func() bool { c, _ := p.Built(); return c != nil && p.Settled() })

	onMain(t, func() {
		n := p.PickerSyncs()

		for range 10 {
			p.Update(s.Results.Current())
		}

		if d := p.PickerSyncs() - n; d != 0 {
			t.Errorf("%d rebuilds for 10 unchanged updates", d)
		}

		s.SelectTab(TabResults)

		pk := p.Resolved().Picks
		pk.Agg = chartdata.Max
		p.SetPicks(pk)

		if d := p.PickerSyncs() - n; d != 0 {
			t.Errorf("%d rebuilds while hidden", d)
		}

		s.SelectTab(TabChart)

		if d := p.PickerSyncs() - n; d != 1 {
			t.Errorf("%d rebuilds on show after a change, want 1", d)
		}
	})
}

func TestPaletteNote(t *testing.T) {
	cases := []struct {
		pal    colorscale.Palette
		series int
		want   string
	}{
		{colorscale.Tableau10, 12, ""},
		{colorscale.OkabeIto, 8, ""},
		{colorscale.OkabeIto, 9, "Series 9 may be hard to tell apart for colour-blind readers"},
		{colorscale.OkabeIto, 10, "Series 9–10 may be hard to tell apart for colour-blind readers"},
		{colorscale.TolMuted, 12, "Series 10–12 may be hard to tell apart for colour-blind readers"},
	}

	for _, c := range cases {
		if got := paletteNote(c.pal, c.series); got != c.want {
			t.Errorf("%v, %d series: %q, want %q", c.pal, c.series, got, c.want)
		}
	}
}

// A hover box taller than the plot ends with "+N more" in its place.
func TestCapRows(t *testing.T) {
	h := ChartHover{Names: make([]string, 12), Rows: make([]string, 12)}

	if got := capRows(h, 500, hoverRow); got.More != 0 || len(got.Rows) != 12 {
		t.Fatalf("tall plot: %d rows, more %d", len(got.Rows), got.More)
	}

	got := capRows(h, 120, hoverRow) // (120-8)/16 = 7 rows: header + 6
	if got.More != 7 || len(got.Rows) != 6 || got.Names[5] != "+7 more" {
		t.Fatalf("short plot: %d rows, more %d, last %q", len(got.Rows), got.More, got.Names[len(got.Names)-1])
	}
}
