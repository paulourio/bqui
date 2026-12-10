//go:build darwin

package smoke

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
	"github.com/paulourio/bqui/internal/ui"
)

// uiFontBig is the interface size the flow switches to; uiFontTooBig is
// past theme.MaxUIFontSize (the file's value must be refused).
const (
	uiFontBig    = 18
	uiFontTooBig = 30
	// A theme with sizes of its own, which the interface size must not
	// override.
	uiFontThemeEditor = 15.0
	uiFontThemeGrid   = 10.0
)

// uiFontSizes is what the interface size moves: text, rows and bars.
type uiFontSizes struct {
	UI                 float64 // appkit.UIFontSize
	Cost               float64 // a status bar label
	Header             float64 // the results grid's column title
	HeaderHeight       float64
	ExplorerRow        float64 // a one-column tree's row
	PlanRow            float64 // an outline with columns (fixed rows)
	Bar                float64 // the status bar's height
	Editor             float64 // Monaco
	Results, History   float64 // grid cell fonts
	ResultsLevel       int     // the results pane's zoom level
	ExplorerCell       float64 // a tree row's text, from a reused cell
	SidebarHead        float64 // a sidebar section head's title (Folders)
	ExplorerRowsLoaded bool
	// The sidebar's minimum and current widths, and its Explorer and
	// Workbooks switch's width.
	SideMin, SideWidth, SideSwitch float64
	// Drawn text: the execution graph's node width (0: no plan).
	GraphNodeW float64
	// The chart toolbar's pop-up text and the chart's own text.
	PopUpFont, ChartFont float64
}

type uiFontResult struct {
	Base, Big, Themed, Refused, Back uiFontSizes
	Shot                             string
	ShotOK                           bool
	// The status bar at 900 pt with the health indicator's text showing.
	NarrowHealth []string // what is wrong ("" none)
	Err          string
}

// uiFontFlow sets [ui.appearance] font_size in the user file and has the
// app reread it, as coming to the front does: with the results zoomed in
// by two steps, at 18 points, with a theme that sets its own sizes, with a
// refused value, and back to the default. It leaves the user file as it
// found it.
func uiFontFlow(s *ui.Shell, dir string) uiFontResult {
	var r uiFontResult

	user := filepath.Join(dir, "state", bqconfig.FileName)
	saved, readErr := os.ReadFile(user)

	var origThemes []*theme.Theme

	onMain(func() { origThemes = slices.Clone(s.Themes) })

	restore := func() {
		if readErr == nil {
			_ = os.WriteFile(user, saved, filePerm) //nolint:gosec // the smoke run's own settings file
		} else {
			_ = os.Remove(user)
		}

		onMain(func() {
			s.Themes = slices.Clone(origThemes)
			s.ApplyUserSettings()
		})
	}
	defer restore()

	if run := waitRun(s, func() { s.RunSQL(zoomQuery) }); run == nil || run.Snapshot().State != app.RunDone {
		r.Err = "the query did not finish"

		return r
	}

	onMain(func() {
		s.SelectTab(ui.TabResults)
		objc.Msg(s.Window, "makeFirstResponder:", s.Results.Table.View)
		s.ZoomIn()
		s.ZoomIn()
	})

	r.Base = uiFontMeasure(s, 0)

	write := func(size int) bool {
		text := fmt.Sprintf("[ui.appearance]\nfont_size = %d\n", size)
		if err := os.WriteFile(user, []byte(text), filePerm); err != nil {
			r.Err = err.Error()

			return false
		}

		onMain(s.ApplyUserSettings)

		return true
	}

	if !write(uiFontBig) {
		return r
	}

	r.Big = uiFontMeasure(s, theme.Fonts{}.Editor(uiFontBig))
	r.Shot = "ui-font-18.png"

	time.Sleep(settleDelay)
	onMain(func() {
		err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot))
		r.ShotOK = err == nil

		if err != nil {
			r.Shot += ": " + err.Error()
		}
	})

	r.NarrowHealth = narrowHealthLabel(s)

	// A theme's own sizes win; the zoom still adds to them.
	onMain(func() {
		base := theme.Find(s.Themes, theme.DefaultName)
		own := *base
		own.Name = "SmokeOwnSizes"
		own.Fonts.EditorSize, own.Fonts.GridSize = uiFontThemeEditor, uiFontThemeGrid
		s.Themes = append(s.Themes, &own)
		s.ApplyTheme(own.Name)
	})

	r.Themed = uiFontMeasure(s, uiFontThemeEditor)

	onMain(func() {
		s.Themes = slices.Clone(origThemes)
		s.ApplyTheme(theme.DefaultName)
	})

	if !write(uiFontTooBig) {
		return r
	}

	r.Refused = uiFontMeasure(s, r.Base.Editor)

	restore()

	r.Back = uiFontMeasure(s, r.Base.Editor)

	onMain(func() {
		objc.Msg(s.Window, "makeFirstResponder:", s.Results.Table.View)
		s.ActualSize()
		s.Editor.Focus()
	})

	return r
}

// uiFontMeasure reads the sizes, waiting up to loadTimeout for Monaco to
// show editor (0: whatever it shows).
func uiFontMeasure(s *ui.Shell, editor float64) uiFontSizes {
	var z uiFontSizes

	onMain(func() {
		objc.Msg(s.Window, "layoutIfNeeded")

		header := objc.Msg(s.Results.Table.View, "headerView")
		cols := objc.ArrayItems(objc.Msg(s.Results.Table.View, "tableColumns"))

		z = uiFontSizes{
			UI:           appkit.UIFontSize(),
			Cost:         fontSize(s.Cost),
			HeaderHeight: appkit.ViewBounds(header).Size.Height,
			PlanRow:      objc.Send[float64](s.Plan.Outline.View, "rowHeight"),
			Bar:          appkit.ViewBounds(s.Bar.View).Size.Height,
			Results:      s.Results.Table.FontSize(),
			History:      s.History.Table.FontSize(),
			ResultsLevel: s.Zoom().Level(app.ZoomResults),
			GraphNodeW:   s.Graph.Layout().NodeW,
			PopUpFont:    fontSize(s.Chart.YPicker()),
			ChartFont:    s.Chart.FontSize(),
		}
		z.SideMin, z.SideSwitch = s.SidebarFit()
		z.SideWidth, _, _ = s.SidebarWidth()

		if len(cols) > 0 {
			z.Header = titleSize(objc.Msg(cols[0], "headerCell"))
		}

		// The first sidebar row that is not a section header: headers are
		// group rows, which keep AppKit's own height.
		if h := s.SidebarRowHeight(); h > 0 {
			z.ExplorerRow = h
			z.ExplorerRowsLoaded = true
			z.SidebarHead, z.ExplorerCell = s.SidebarFonts()
		}
	})

	deadline := time.Now().Add(loadTimeout)
	for z.Editor = editorFontSize(s); editor > 0 && z.Editor != editor && time.Now().Before(deadline); {
		time.Sleep(pollInterval)
		z.Editor = editorFontSize(s)
	}

	return z
}

// titleSize is the size a column title draws at: its attributed title's
// font, else the cell's font.
func titleSize(cell objc.ID) float64 {
	if str := objc.Msg(cell, "attributedStringValue"); str != objc.Nil && objc.Send[uint64](str, "length") > 0 {
		font := objc.Msg(str, "attribute:atIndex:effectiveRange:", objc.String("NSFont"), uint64(0), objc.Nil)
		if font != objc.Nil {
			return objc.Send[float64](font, "pointSize")
		}
	}

	return fontSize(cell)
}

// fontSize is a control's or cell's font size (0 without one).
func fontSize(v objc.ID) float64 {
	if v == objc.Nil {
		return 0
	}

	font := objc.Msg(v, "font")
	if font == objc.Nil {
		return 0
	}

	return objc.Send[float64](font, "pointSize")
}

func uiFontChecks(rep *Report, r uiFontResult) {
	if r.Err != "" {
		rep.check("ui-font-size", false, "%s", r.Err)

		return
	}

	b, g := r.Base, r.Big
	ratio := float64(uiFontBig) / theme.DefaultUIFontSize
	near := func(got, want float64) bool { return math.Abs(got-want) < 0.01 }
	grid := theme.Fonts{}.Grid(uiFontBig)

	rep.check("ui-font-size-base", b.UI == theme.DefaultUIFontSize && b.Cost > 0 && b.Header > 0 && b.ResultsLevel == 2,
		"default: %+v", b)

	// The zoomed results' column title also carries the cells' zoom over
	// the grid size, which the zoom's added points change with the size.
	baseGrid := theme.Fonts{}.Grid(theme.DefaultUIFontSize)
	wantHeader := 0.0

	if b.Results > 0 && grid > 0 {
		wantHeader = b.Header * baseGrid / b.Results * ratio * g.Results / grid
	}

	rep.check("ui-font-size-text", g.UI == uiFontBig && near(g.Cost, b.Cost*ratio) && near(g.Header, wantHeader) &&
		b.ExplorerCell > 0 && near(g.ExplorerCell, b.ExplorerCell*ratio) && b.SidebarHead > 0 && near(g.SidebarHead, b.SidebarHead*ratio),
		"at %d: status label %.2f → %.2f, column title %.2f → %.2f (want %.2f), tree row %.2f → %.2f, section head %.2f → %.2f (×%.3f)",
		uiFontBig, b.Cost, g.Cost, b.Header, g.Header, wantHeader, b.ExplorerCell, g.ExplorerCell, b.SidebarHead, g.SidebarHead, ratio)

	rep.check("ui-font-size-editor-grids", g.Editor == uiFontBig && near(g.History, grid) &&
		near(g.Results, grid+float64(g.ResultsLevel)) && g.ResultsLevel == 2,
		"editor %v (want %d), history %.2f and results %.2f at zoom %+d (want %.2f, %.2f)",
		g.Editor, uiFontBig, g.History, g.Results, g.ResultsLevel, grid, grid+2)

	rows := g.PlanRow >= math.Ceil(b.PlanRow*ratio)-1 && g.HeaderHeight == b.HeaderHeight &&
		g.Bar >= math.Ceil(b.Bar*ratio)-1 && (!b.ExplorerRowsLoaded || g.ExplorerRow > b.ExplorerRow)
	rep.check("ui-font-size-rows", rows,
		"explorer row %v → %v, plan row %v → %v, header %v → %v, status bar %v → %v",
		b.ExplorerRow, g.ExplorerRow, b.PlanRow, g.PlanRow, b.HeaderHeight, g.HeaderHeight, b.Bar, g.Bar)

	// The sidebar may not get narrower than its head needs: at 18 points the
	// Search field and star outgrow the default minimum.
	fits := func(z uiFontSizes) bool {
		return z.SideSwitch > 0 && z.SideMin >= z.SideSwitch && z.SideWidth >= z.SideSwitch
	}
	rep.check("ui-font-size-sidebar-switch", fits(b) && fits(g) && g.SideSwitch > b.SideSwitch && r.Back.SideMin == b.SideMin,
		"head needs %.0f → %.0f pt, sidebar minimum %.0f → %.0f → %.0f, width %.0f → %.0f",
		b.SideSwitch, g.SideSwitch, b.SideMin, g.SideMin, r.Back.SideMin, b.SideWidth, g.SideWidth)

	t := r.Themed
	rep.check("ui-font-size-theme-wins", t.Editor == uiFontThemeEditor && t.History == uiFontThemeGrid &&
		t.Results == uiFontThemeGrid+2 && near(t.Cost, g.Cost),
		"theme sizes %v/%v at interface %v: editor %v, history %v, results %v (zoom +2), status label %.2f",
		uiFontThemeEditor, uiFontThemeGrid, t.UI, t.Editor, t.History, t.Results, t.Cost)

	f := r.Refused
	rep.check("ui-font-size-refused", f.UI == theme.DefaultUIFontSize && near(f.Cost, b.Cost) && f.Editor == b.Editor,
		"font_size = %d keeps the default: interface %v, status label %.2f, editor %v",
		uiFontTooBig, f.UI, f.Cost, f.Editor)

	k := r.Back
	same := near(k.Cost, b.Cost) && near(k.Header, b.Header) && near(k.ExplorerCell, b.ExplorerCell) && near(k.SidebarHead, b.SidebarHead) && k.HeaderHeight == b.HeaderHeight &&
		k.ExplorerRow == b.ExplorerRow && k.PlanRow == b.PlanRow && k.Bar == b.Bar && k.Editor == b.Editor &&
		k.Results == b.Results && k.History == b.History
	rep.check("ui-font-size-round-trip", same, "back at the default: %+v (was %+v)", k, b)

	rep.check("ui-font-size-screenshot", r.ShotOK, "%s", r.Shot)
	rep.check("ui-font-size-narrow-health", len(r.NarrowHealth) == 0,
		"at 900 pt and %d pt, the health indicator's text fits the status bar: %s", uiFontBig, strings.Join(r.NarrowHealth, "; "))

	uiFontDrawnCheck(rep, b, g, k, ratio)
}

// uiFontDrawnCheck: text sized outside the label helpers (the execution
// graph, the chart toolbar's pop-ups, the chart) moves with the
// interface size and comes back.
func uiFontDrawnCheck(rep *Report, b, g, k uiFontSizes, ratio float64) {
	if b.GraphNodeW == 0 {
		rep.check("ui-font-size-drawn", false, "no plan in the execution graph")

		return
	}

	near := func(got, want float64) bool { return math.Abs(got-want) < 0.01 }
	measures := []struct {
		name          string
		base, big, at float64
	}{
		{"graph node width", b.GraphNodeW, g.GraphNodeW, k.GraphNodeW},
		{"pop-up font", b.PopUpFont, g.PopUpFont, k.PopUpFont},
		{"chart font", b.ChartFont, g.ChartFont, k.ChartFont},
	}

	ok := true
	text := make([]string, 0, len(measures))

	for _, m := range measures {
		ok = ok && m.base > 0 && near(m.big, m.base*ratio) && near(m.at, m.base)
		text = append(text, fmt.Sprintf("%s %.2f → %.2f → %.2f", m.name, m.base, m.big, m.at))
	}

	rep.check("ui-font-size-drawn", ok, "%s (×%.3f)", strings.Join(text, ", "), ratio)
}

// narrowHealthLabel narrows the window to 900 pt, shows a service issue
// in the health indicator, and lists what does not fit: the indicator
// truncated or outside the bar, or the bar's message over the segments.
// It restores the window and the real health.
func narrowHealthLabel(s *ui.Shell) []string {
	var (
		errs  []string
		frame appkit.Rect
	)

	onMain(func() {
		frame = objc.Send[appkit.Rect](s.Window, "frame")
		appkit.WindowResize(s.Window, layoutNarrowWidth, layoutNarrowHeight)
		s.ShowHealthSnapshot(app.HealthSnapshot{Services: []app.ServiceHealth{
			{Name: "BigQuery", State: app.HealthOK},
			{Name: "Autocomplete", State: app.HealthDegraded, Detail: "Kiro login expired"},
		}})
		layoutWindow(s.Window)
	})
	pumpMainLoop()

	onMain(func() {
		btn := s.HealthButton()
		f := appkit.ViewFrameIn(btn, objc.Nil)
		bar := appkit.ViewFrameIn(s.Bar.View, objc.Nil)
		fit := objc.Send[appkit.Size](btn, "fittingSize")

		if title := objc.GoString(objc.Msg(btn, "title")); title != "Autocomplete" {
			errs = append(errs, fmt.Sprintf("indicator text %q, want \"Autocomplete\"", title))
		}

		if f.Size.Width+0.5 < fit.Width {
			errs = append(errs, fmt.Sprintf("indicator %.1f pt wide, needs %.1f", f.Size.Width, fit.Width))
		}

		if f.Origin.X < bar.Origin.X || f.Origin.X+f.Size.Width > bar.Origin.X+bar.Size.Width+0.5 {
			errs = append(errs, fmt.Sprintf("indicator %+v outside the bar %+v", f, bar))
		}

		errs = append(errs, checkStatusBar(s)...)

		s.ShowHealthSnapshot(s.HealthSnapshot())
		objc.Msg(s.Window, "setFrame:display:", frame, true)
		layoutWindow(s.Window)
	})

	return errs
}
