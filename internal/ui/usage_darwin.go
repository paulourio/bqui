//go:build darwin

package ui

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/objc"
)

const usageScopeMetaKey = "usage_scope"

// usageScopeLabels are the usage popover's scope switcher labels, indexed by
// app.UsageScope (UsageScopeAll = 0, UsageScopeBqui = 1).
var usageScopeLabels = []string{
	app.UsageScopeAll:  "All my jobs",
	app.UsageScopeBqui: "bqui only",
}

// Usage popover geometry (points). The popover's height follows its content
// (syncPopover).
const (
	usagePopWidth    = 400.0
	usagePopInset    = 16.0 // around the content, on every side
	usageSectionGap  = 12.0 // between the header, separator and chart
	usageHeaderLines = 4.0  // between the header's title and summary lines
	usageChartH      = 156.0
	usageMinLeft     = 44.0
	usageRight       = 12.0
	usageTop         = 8.0
	usageBottom      = 22.0
	usageLabelGap    = 6.0
	usageFontSize    = 10.0
	usageHoverPad    = 6.0
	usageHoverGap    = 8.0
	usageZeroBarH    = 1.5
	usageBarGapFrac  = 0.25
)

// usageSegment is the status bar's daily slot-time usage button and its
// 30-day bar chart popover. Main thread only.
type usageSegment struct {
	s      *Shell
	button objc.ID
	pop    *appkit.Popover

	title      objc.ID
	scope      *appkit.Segmented
	refreshBtn objc.ID
	metaLbl    objc.ID
	todayLbl   objc.ID
	totalLbl   objc.ID
	canvas     objc.ID
	chart      *usageCanvas
	// root is the popover's content, rootW its width constraint and
	// chartH the chart's height constraint. The closed popover is outside
	// every window, so a size change reaches it when it next shows
	// (fitPopover).
	root, rootW, chartH objc.ID
}

// usageTitleSize is the popover title's size at the default interface
// size; fitPopover reads the title to learn the size the popover is at.
const usageTitleSize = 12.0

// initUserUsage loads the persisted usage scope (defaulting to UsageScopeAll)
// and sets up the per-project BigQuery user job syncer. Background syncing
// starts only when startSync is true (the app and usage tests).
func (a *App) initUserUsage(startSync bool) {
	a.usageScope = app.UsageScopeAll

	db := a.usage.DB()
	if db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if v, err := db.Meta(ctx, usageScopeMetaKey); err == nil {
			a.usageScope = app.ParseUsageScope(v)
		}
		cancel()
	}

	a.userUsage = app.NewUserUsage(app.UserUsageOptions{
		DB:      db,
		Jobs:    a.opts.Jobs,
		Project: a.settings.BillingProject,
		Pricing: a.usage.Pricing(),
		Log:     slog.Default(),
		OnChange: func() {
			objc.Main(func() { // app-wide
				a.refreshUsageBars()
			})
		},
	})

	if startSync && a.opts.Jobs != nil {
		a.userUsage.Start()
	}
}

// StopUserUsage stops the background user-wide usage sync loop and waits for
// queued SQLite writes to finish.
func (a *App) StopUserUsage() {
	if a.userUsage != nil {
		a.userUsage.Close()
	}
}

// UsageScope returns the active usage display scope (All my jobs or bqui only).
func (a *App) UsageScope() app.UsageScope { return a.usageScope }

// SetUsageScope switches between all user BigQuery jobs and bqui-only usage
// across every open window and persists the choice.
func (a *App) SetUsageScope(scope app.UsageScope) {
	if scope != app.UsageScopeAll && scope != app.UsageScopeBqui {
		return
	}

	if scope == a.usageScope {
		return
	}

	a.usageScope = scope

	if a.usage != nil && a.usage.DB() != nil {
		db := a.usage.DB()
		val := scope.String()

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			_ = db.SetMeta(ctx, usageScopeMetaKey, val)
		}()
	}

	a.refreshUsageBars()
}

// RefreshUsage triggers an immediate refresh of the user's BigQuery jobs for
// the active billing project.
func (a *App) RefreshUsage() {
	if a.userUsage != nil {
		a.userUsage.RefreshNow()
	}
}

// UsageSummary returns the current 30-day usage summary for the active scope.
func (a *App) UsageSummary() app.UsageSummary {
	if a.usageScope == app.UsageScopeAll && a.userUsage != nil {
		return a.userUsage.Summary()
	}

	if a.usage == nil {
		return app.UsageSummary{}
	}

	return a.usage.Summary()
}

// refreshUsageBars updates only the status bar usage button and open popover
// across every open window (called on background sync ticks and scope toggles).
func (a *App) refreshUsageBars() {
	for _, s := range a.windows {
		if s.usageBar != nil {
			s.usageBar.refresh()
		}
	}
}

// newUsageSegment builds the status bar usage button and inserts it right
// after the cost estimate segment.
func (s *Shell) newUsageSegment() {
	u := &usageSegment{s: s}
	u.button = newStatusButton("Today $0.00", "", "Daily usage", u.toggle)
	appkit.SetCompressionResistance(u.button, appkit.OrientHorizontal, appkit.PriorityDefaultHigh)

	s.Bar.insertNextTo(u.button, s.Bar.cost, true)
	s.usageBar = u
	u.refresh()
}

func (u *usageSegment) ensurePopover() {
	if u.pop != nil {
		return
	}

	u.title = appkit.BoldLabel("Usage — Last 30 Days (UTC)", usageTitleSize)
	u.scope = appkit.NewSegmented(usageScopeLabels, func(i int) {
		u.s.SetUsageScope(app.UsageScope(i))
	})
	u.scope.SetRounded()
	u.scope.Select(int(u.s.UsageScope()))

	u.refreshBtn = newStatusButton("Refresh", "Refresh BigQuery jobs", "Refresh usage", func() {
		u.s.RefreshUsage()
	})
	objc.Msg(u.refreshBtn, "setImage:", appkit.SymbolImage("arrow.clockwise", "Refresh"))
	objc.Msg(u.refreshBtn, "setImagePosition:", statusButtonImageLeading)

	scopeSpacer := appkit.NewView()
	appkit.SetHuggingPriority(scopeSpacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	appkit.SetCompressionResistance(scopeSpacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	scopeRow := appkit.HStack(8, u.scope.View, scopeSpacer, u.refreshBtn)

	u.metaLbl = appkit.Label("", statusFontSize)
	objc.Msg(u.metaLbl, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	objc.Msg(u.metaLbl, "setUsesSingleLineMode:", true)
	objc.Msg(u.metaLbl, "setMaximumNumberOfLines:", int64(1))
	objc.Msg(u.metaLbl, "setLineBreakMode:", lineBreakTruncatingTail)

	u.todayLbl = appkit.Label("", statusFontSize)
	objc.Msg(u.todayLbl, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	u.totalLbl = appkit.Label("", statusFontSize)
	objc.Msg(u.totalLbl, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))

	u.chart = &usageCanvas{hover: -1}
	u.canvas = appkit.NewCanvas(u.chart)
	u.chart.canvas = u.canvas
	appkit.UseAutoLayout(u.canvas)
	u.chartH = appkit.EqualConst(appkit.Anchor(u.canvas, "heightAnchor"), appkit.UISize(usageChartH))
	appkit.Activate(u.chartH)

	sep := objc.Msg(objc.New("NSBox"), "autorelease")
	objc.Msg(sep, "setBoxType:", boxTypeSeparator)
	appkit.UseAutoLayout(sep)

	header := appkit.VStack(usageHeaderLines, 0, u.title, scopeRow, u.metaLbl, u.todayLbl, u.totalLbl)
	body := appkit.VStack(usageSectionGap, 0, header, sep, u.canvas)

	u.root = appkit.NewView()
	appkit.AddFilling(u.root, body, usagePopInset)
	u.rootW = appkit.EqualConst(appkit.Anchor(u.root, "widthAnchor"), appkit.UISize(usagePopWidth))
	appkit.Activate(u.rootW)

	u.pop = appkit.NewPopover(u.root, appkit.UISize(usagePopWidth), u.fittedHeight(), nil)
	if u.s.opts.Deterministic {
		u.pop.SetAnimates(false)
	}

	u.syncPopover(u.s.UsageSummary())
}

func (u *usageSegment) toggle() {
	if u.pop != nil && u.pop.Shown() {
		u.pop.Close()

		return
	}

	if u.s.healthBar != nil && u.s.healthBar.pop != nil {
		u.s.healthBar.pop.Close()
	}

	u.ensurePopover()
	u.fitPopover()
	u.syncPopover(u.s.UsageSummary())
	u.pop.Show(u.button, appkit.EdgeMaxY)
}

// fitPopover moves the popover's text, chart and size to the current
// interface size. The text's scale is read from the title, not
// remembered: an open popover's window is among those
// appkit.RescaleWindows visits, so its text may have moved already, and
// it must not move twice.
func (u *usageSegment) fitPopover() {
	if u.pop == nil {
		return
	}

	if got := objc.Send[float64](objc.Msg(u.title, "font"), "pointSize"); got > 0 {
		if ratio := appkit.UISize(usageTitleSize) / got; math.Abs(ratio-1) > 1e-9 {
			appkit.RescaleView(u.root, ratio)
			u.scope.ResetWidths()
		}
	}

	objc.Msg(u.chartH, "setConstant:", appkit.UISize(usageChartH))
	objc.Msg(u.rootW, "setConstant:", appkit.UISize(usagePopWidth))
	u.pop.SetSize(appkit.UISize(usagePopWidth), u.fittedHeight())
}

// fittedHeight is the height the popover's content needs at its width.
func (u *usageSegment) fittedHeight() float64 {
	return objc.Send[appkit.Size](u.root, "fittingSize").Height
}

// rescaleUI fits an open popover to a new interface size after
// appkit.RescaleWindows; a closed one is fitted when it next shows.
func (u *usageSegment) rescaleUI() {
	if u != nil && u.pop != nil && u.pop.Shown() {
		u.fitPopover()
	}
}

func (u *usageSegment) refresh() {
	if u == nil || u.s == nil || u.s.usage == nil {
		return
	}

	sum := u.s.UsageSummary()
	objc.Msg(u.button, "setTitle:", objc.String(sum.StatusLabel()))
	objc.Msg(u.button, "setToolTip:", objc.String(sum.ToolTip()))

	if u.pop != nil && u.pop.Shown() {
		u.syncPopover(sum)
	}
}

func usageMetaText(sum app.UsageSummary) string {
	if sum.Scope != app.UsageScopeAll {
		return ""
	}

	if sum.Project == "" {
		return "Choose a billing project in the status bar."
	}

	if st := sum.SyncStatus(); st != "" {
		return sum.Project + " · " + st
	}

	if !sum.SyncedAt.IsZero() {
		return sum.Project + " · Synced " + sum.SyncedAt.Local().Format("15:04")
	}

	return sum.Project
}

func (u *usageSegment) syncPopover(sum app.UsageSummary) {
	if u.pop == nil {
		return
	}

	u.scope.Select(int(sum.Scope))

	showRefresh := sum.Scope == app.UsageScopeAll && sum.Project != ""
	appkit.SetHidden(u.refreshBtn, !showRefresh)
	objc.Msg(u.refreshBtn, "setEnabled:", showRefresh && !sum.Loading)

	meta := usageMetaText(sum)
	appkit.SetHidden(u.metaLbl, meta == "")
	appkit.SetString(u.metaLbl, meta)
	appkit.SetToolTip(u.metaLbl, sum.SyncError)

	switch {
	case sum.Scope == app.UsageScopeAll && sum.Pricing.Shown():
		appkit.SetString(u.todayLbl, fmt.Sprintf(
			"Today: %s (%s · %d jobs)",
			sum.Pricing.Format(sum.TodayCost), app.FormatSlotTime(sum.TodaySlotMs), sum.TodayJobs,
		))
	case sum.Scope == app.UsageScopeAll:
		appkit.SetString(u.todayLbl, fmt.Sprintf(
			"Today: %s (%d jobs)",
			app.FormatSlotTime(sum.TodaySlotMs), sum.TodayJobs,
		))
	case sum.Pricing.Shown():
		appkit.SetString(u.todayLbl, fmt.Sprintf(
			"Today: %s (%s · %d jobs) · Session: %s (%d jobs)",
			sum.Pricing.Format(sum.TodayCost), app.FormatSlotTime(sum.TodaySlotMs), sum.TodayJobs,
			sum.Pricing.Format(sum.SessionCost), sum.SessionJobs,
		))
	default:
		appkit.SetString(u.todayLbl, fmt.Sprintf(
			"Today: %s (%d jobs) · Session: %s (%d jobs)",
			app.FormatSlotTime(sum.TodaySlotMs), sum.TodayJobs,
			app.FormatSlotTime(sum.SessionSlotMs), sum.SessionJobs,
		))
	}

	if sum.Pricing.Shown() {
		appkit.SetString(u.totalLbl, fmt.Sprintf(
			"30-day total: %s (%s · %d jobs) · %s",
			sum.Pricing.Format(sum.Total30Cost), app.FormatSlotTime(sum.Total30SlotMs), sum.Total30Jobs,
			sum.Pricing.Rate(),
		))
	} else {
		appkit.SetString(u.totalLbl, fmt.Sprintf(
			"30-day total: %s (%d jobs)",
			app.FormatSlotTime(sum.Total30SlotMs), sum.Total30Jobs,
		))
	}

	u.chart.summary = sum
	appkit.SetNeedsDisplay(u.canvas)
	u.pop.SetSize(appkit.UISize(usagePopWidth), u.fittedHeight())
}

func (u *usageSegment) close() {
	if u == nil {
		return
	}

	if u.pop != nil {
		u.pop.Release()
		u.pop = nil
	}
}

// usageCanvas draws the 30-day daily usage bar chart using internal/chart for
// Y-axis tick layout and scaling.
type usageCanvas struct {
	canvas  objc.ID
	summary app.UsageSummary
	hover   int // hovered day index, -1 for none
	plot    appkit.Rect
	step    float64
}

func (c *usageCanvas) values() (ys []float64, maxY float64, formatTick func(float64) string) {
	ys = make([]float64, len(c.summary.Days))
	priced := c.summary.Pricing.Shown()

	for i, d := range c.summary.Days {
		v := app.SlotHours(d.SlotMs)
		if priced {
			v = d.Cost
		}

		ys[i] = v
		maxY = max(maxY, v)
	}

	if maxY <= 0 {
		maxY = 1.0
		if priced {
			maxY = 0.10
		}
	}

	if priced {
		return ys, maxY, c.summary.Pricing.Tick
	}

	return ys, maxY, func(v float64) string {
		if v == 0 {
			return "0h"
		}

		return fmt.Sprintf("%.2gh", v)
	}
}

func (c *usageCanvas) Draw(bounds appkit.Rect) {
	if bounds.Size.Width < 80 || bounds.Size.Height < 50 {
		return
	}

	fs := appkit.UISize(usageFontSize)
	font := appkit.SystemFont(fs, appkit.WeightRegular, false)
	bold := appkit.SystemFont(fs, appkit.WeightSemibold, false)
	bottom := appkit.UISize(usageBottom)
	labelCol := appkit.SystemColor("labelColor")
	secCol := appkit.SystemColor("secondaryLabelColor")
	gridCol := appkit.WithAlpha(appkit.SystemColor("separatorColor"), 0.7)
	axisCol := appkit.SystemColor("tertiaryLabelColor")
	bandCol := appkit.WithAlpha(appkit.SystemColor("labelColor"), 0.07)

	ys, maxY, fmtTick := c.values()
	plotH := bounds.Size.Height - usageTop - bottom

	yAxis := chart.Linear(chart.Domain{Min: 0, Max: maxY}, chart.Space{
		ExtentPx: plotH,
		Vertical: true,
		LabelPx:  func(string) float64 { return fs + 4 },
		GapPx:    10,
	}, chart.LinearOptions{IncludeZero: true, Nice: true})

	left, yLabels := measureUsageYLabels(yAxis.Ticks, fmtTick, font)
	plotW := bounds.Size.Width - left - usageRight

	if plotW < 40 || len(ys) == 0 {
		return
	}

	c.plot = appkit.MakeRect(left, usageTop, plotW, plotH)
	c.step = plotW / float64(len(ys))
	baseY := usageTop + yAxis.Scale.Pos(0)

	// Gridlines and Y-axis labels.
	for i, tk := range yAxis.Ticks {
		y := usageTop + tk.Pos
		appkit.FillRoundedRect(appkit.MakeRect(left, y, plotW, 0.5), 0, gridCol)

		r := appkit.MakeRect(0, y-fs*0.65, left-usageLabelGap, fs+4)
		appkit.DrawTextAligned(yLabels[i], r, font, secCol, appkit.AlignRight)
	}

	if c.hover >= 0 && c.hover < len(ys) {
		hx := left + float64(c.hover)*c.step
		appkit.FillRoundedRect(appkit.MakeRect(hx, usageTop, c.step, plotH), 2, bandCol)
	}

	c.drawBars(ys, left, baseY, yAxis.Scale)
	appkit.FillRoundedRect(appkit.MakeRect(left, baseY, plotW, 1), 0, axisCol)
	c.drawXLabels(left, plotW, baseY, font, secCol)

	if c.hover >= 0 && c.hover < len(ys) {
		c.drawHover(bounds, c.summary.Days[c.hover], font, bold, labelCol, secCol)
	}
}

func measureUsageYLabels(ticks []chart.Tick, fmtTick func(float64) string, font objc.ID) (float64, []string) {
	left := usageMinLeft
	labels := make([]string, len(ticks))

	for i, tk := range ticks {
		lbl := fmtTick(tk.Value)
		labels[i] = lbl
		left = max(left, appkit.TextSize(lbl, font).Width+usageLabelGap+4)
	}

	return left, labels
}

func (c *usageCanvas) drawBars(ys []float64, left, baseY float64, scale chart.Scale) {
	barCol := appkit.WithAlpha(appkit.SystemColor("controlAccentColor"), 0.75)
	todayCol := appkit.SystemColor("controlAccentColor")
	zeroCol := appkit.WithAlpha(appkit.SystemColor("tertiaryLabelColor"), 0.5)
	barW := math.Max(2, c.step*(1-usageBarGapFrac))
	last := len(ys) - 1

	for i, v := range ys {
		x := left + float64(i)*c.step + (c.step-barW)/2

		if v <= 0 {
			appkit.FillRoundedRect(appkit.MakeRect(x, baseY-usageZeroBarH, barW, usageZeroBarH), 0.5, zeroCol)

			continue
		}

		topY := usageTop + scale.Pos(v)
		h := math.Max(2, baseY-topY)
		col := barCol
		if i == last || i == c.hover {
			col = todayCol
		}

		appkit.FillRoundedRect(appkit.MakeRect(x, baseY-h, barW, h), 1.5, col)
	}
}

func (c *usageCanvas) drawXLabels(left, plotW, baseY float64, font, secCol objc.ID) {
	n := len(c.summary.Days)
	anchors := []int{0, 7, 14, 21, n - 1}

	for _, idx := range anchors {
		if idx < 0 || idx >= n {
			continue
		}

		cx := left + (float64(idx)+0.5)*c.step
		lbl := c.summary.Days[idx].Date.Format("Jan 2")
		w := appkit.TextSize(lbl, font).Width + 4
		lx := math.Max(left, math.Min(cx-w/2, left+plotW-w))
		appkit.DrawTextAligned(lbl, appkit.MakeRect(lx, baseY+4, w, appkit.UISize(usageBottom)-4), font, secCol, appkit.AlignCenter)
	}
}

func (c *usageCanvas) drawHover(bounds appkit.Rect, day app.UsageDayPoint, font, bold, labelCol, secCol objc.ID) {
	lines := []string{day.Day + " (UTC)"}
	if c.summary.Pricing.Shown() {
		lines = append(lines, c.summary.Pricing.Format(day.Cost)+" (slot time)")
	}

	lines = append(lines, fmt.Sprintf("%s · %d jobs", app.FormatSlotTime(day.SlotMs), day.Jobs))
	if day.BytesBilled > 0 {
		lines = append(lines, app.Bytes(day.BytesBilled)+" billed")
	}

	boxW := 0.0
	lineH := appkit.UISize(usageFontSize) + 4

	for i, l := range lines {
		f := font
		if i == 0 {
			f = bold
		}

		if w := appkit.TextSize(l, f).Width; w > boxW {
			boxW = w
		}
	}

	boxW += usageHoverPad * 2
	boxH := float64(len(lines))*lineH + usageHoverPad*2

	barX := c.plot.Origin.X + (float64(c.hover)+0.5)*c.step
	bx := barX + usageHoverGap
	if bx+boxW > bounds.Size.Width-4 {
		bx = barX - usageHoverGap - boxW
	}

	if bx < 4 {
		bx = 4
	}

	by := usageTop + 4
	box := appkit.MakeRect(bx, by, boxW, boxH)
	bg := appkit.WithAlpha(appkit.SystemColor("windowBackgroundColor"), 0.96)
	border := appkit.SystemColor("separatorColor")
	appkit.FillRoundedRect(box, 5, bg)
	appkit.StrokeRoundedRect(box, 5, 1, border)

	for i, l := range lines {
		f, col := font, secCol
		if i == 0 {
			f, col = bold, labelCol
		}

		appkit.DrawText(l, appkit.MakeRect(bx+usageHoverPad, by+usageHoverPad+float64(i)*lineH, boxW-usageHoverPad*2, lineH), f, col)
	}
}

func (c *usageCanvas) MouseDown(appkit.Point) {}

func (c *usageCanvas) MouseMoved(p appkit.Point) {
	next := -1
	if p.X >= c.plot.Origin.X && p.X <= c.plot.Origin.X+c.plot.Size.Width &&
		p.Y >= c.plot.Origin.Y && p.Y <= c.plot.Origin.Y+c.plot.Size.Height && c.step > 0 {
		idx := int((p.X - c.plot.Origin.X) / c.step)
		if idx >= 0 && idx < len(c.summary.Days) {
			next = idx
		}
	}

	if next != c.hover {
		c.hover = next
		appkit.SetNeedsDisplay(c.canvas)
	}
}

func (c *usageCanvas) MouseExited() {
	if c.hover != -1 {
		c.hover = -1
		appkit.SetNeedsDisplay(c.canvas)
	}
}

// refreshAllUsage updates the usage button, open popover and finished-job
// slot-time pricing across every open window, and the Currency column
// format and bqls' estimates when the currency symbol changed.
func (a *App) refreshAllUsage() {
	if a.usage == nil {
		return
	}

	pricing := a.usage.Pricing()

	for _, s := range a.windows {
		if s.usageBar != nil {
			s.usageBar.refresh()
		}

		if s.Editor != nil && s.Editor.Configured().CostCurrencySymbol != pricing.Symbol {
			s.Editor.ConfigureLSP(a.lspOptions())
		}

		if s.Results != nil {
			s.Results.SetPricing(pricing)
		}

		if s.Job != nil {
			s.Job.SetPricing(pricing)
		}

		if s.Inspector != nil {
			s.Inspector.SetPricing(pricing)
		}
	}

	for _, w := range a.results {
		w.panes.Results.SetPricing(pricing)
		w.panes.Job.SetPricing(pricing)
	}

	for _, w := range a.inspectors {
		w.pane.SetPricing(pricing)
		w.pane.PreviewPane().SetPricing(pricing)
	}

	if a.columnFormatter.Symbol() != pricing.Symbol {
		a.refreshColumnFormats()
	}
}

// UsageLabel returns the text of the status bar's usage button (tests/smoke).
func (s *Shell) UsageLabel() string {
	if s.usageBar == nil {
		return ""
	}

	return objc.GoString(objc.Msg(s.usageBar.button, "title"))
}

// UsageButton returns the status bar's usage button view (tests/smoke).
func (s *Shell) UsageButton() objc.ID {
	if s.usageBar == nil {
		return objc.Nil
	}

	return s.usageBar.button
}

// ToggleUsagePopover opens or closes the 30-day usage bar chart popover.
func (s *Shell) ToggleUsagePopover() {
	if s.usageBar != nil {
		s.usageBar.toggle()
	}
}

// UsagePopoverShown reports whether the usage chart popover is open.
func (s *Shell) UsagePopoverShown() bool {
	return s.usageBar != nil && s.usageBar.pop != nil && s.usageBar.pop.Shown()
}
