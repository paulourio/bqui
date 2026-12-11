//go:build darwin

package ui

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/kiroapi"
	"github.com/paulourio/bqui/internal/objc"
)

// Service health popover geometry and probe limits. The popover's height
// follows its rows (syncPopover).
const (
	healthPopWidth     = 332.0
	healthPopInset     = 12.0 // around the content, on every side
	healthRowSpacing   = 12.0 // between the header, separator and rows
	healthLineSpacing  = 3.0  // between a row's name line and its detail
	healthDotSize      = 9.0
	healthRowIconSize  = 13.0
	healthTitleSize    = 12.0
	healthProbeTimeout = 2 * time.Second
)

// healthRow holds the views and size constraints for one service inside the
// health popover.
type healthRow struct {
	view   objc.ID
	icon   objc.ID
	iconW  objc.ID
	iconH  objc.ID
	name   objc.ID
	state  objc.ID
	detail objc.ID
	// fullError opens the error window; shown while the service has a
	// problem.
	fullError objc.ID
}

// healthSegment is the status bar's service health indicator dot and popover.
// Main thread only.
type healthSegment struct {
	s          *Shell
	button     objc.ID
	pop        *appkit.Popover
	title      objc.ID
	refreshBtn objc.ID
	body       objc.ID // the vertical stack holding header, separator and rows
	root       objc.ID // the popover's content view
	rootW      objc.ID // width constraint on root
	rows       []healthRow
	snap       app.HealthSnapshot // what the rows show
}

// newHealthSegment builds the status bar health dot button and appends it to
// the trailing side of the status bar.
func (s *Shell) newHealthSegment() {
	h := &healthSegment{s: s}
	h.button = newStatusButton("", "Service health", "Service health", h.toggle)
	objc.Msg(h.button, "setImagePosition:", statusButtonImageOnly)
	appkit.SetCompressionResistance(h.button, appkit.OrientHorizontal, appkit.PriorityRequired)

	s.Bar.AddSegment(h.button)
	s.healthBar = h
	h.refresh(s.HealthSnapshot())
}

// newHealthRow makes the popover's row i.
func (h *healthSegment) newHealthRow(i int) healthRow {
	iconSize := appkit.UISize(healthRowIconSize)
	r := healthRow{
		icon:   objc.Msg(objc.Cls("NSImageView"), "imageViewWithImage:", appkit.SymbolImage("checkmark.circle.fill", "OK")),
		name:   appkit.BoldLabel("", statusFontSize),
		state:  appkit.Label("OK", statusFontSize),
		detail: appkit.Label("", statusFontSize),
	}
	appkit.UseAutoLayout(r.icon)
	r.iconW = appkit.EqualConst(appkit.Anchor(r.icon, "widthAnchor"), iconSize)
	r.iconH = appkit.EqualConst(appkit.Anchor(r.icon, "heightAnchor"), iconSize)
	appkit.Activate(r.iconW, r.iconH)
	objc.Msg(r.icon, "setSymbolConfiguration:",
		objc.Msg(objc.Cls("NSImageSymbolConfiguration"), "configurationWithPointSize:weight:", iconSize, 0.0))

	objc.Msg(r.state, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	objc.Msg(r.detail, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	objc.Msg(r.detail, "setUsesSingleLineMode:", false)
	objc.Msg(r.detail, "setMaximumNumberOfLines:", int64(2))
	objc.Msg(r.detail, "setLineBreakMode:", lineBreakTruncatingTail)

	rowSpacer := appkit.NewView()
	appkit.SetHuggingPriority(rowSpacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	appkit.SetCompressionResistance(rowSpacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	r.fullError = newStatusButton("Show Full Error…", "Show the whole error, to read or copy", "Show full error", func() {
		h.showProblem(i)
	})
	objc.Msg(r.fullError, "setContentTintColor:", appkit.SystemColor("linkColor"))
	appkit.SetHidden(r.fullError, true)

	// The button keeps its natural width, at the row's leading edge.
	fullErrorSpacer := appkit.NewView()
	appkit.SetHuggingPriority(fullErrorSpacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	fullErrorLine := appkit.HStack(0, r.fullError, fullErrorSpacer)

	topLine := appkit.HStack(6, r.icon, r.name, rowSpacer, r.state)
	r.view = appkit.VStack(healthLineSpacing, 0, topLine, r.detail, fullErrorLine)

	return r
}

// showProblem opens the error window on the problem of row i's service.
// The popover closes first: the window takes the focus.
func (h *healthSegment) showProblem(i int) {
	if i >= len(h.snap.Services) {
		return
	}

	svc := h.snap.Services[i]

	if h.pop != nil {
		h.pop.Close()
	}

	h.s.ShowHealthProblem(svc)
}

func (h *healthSegment) ensurePopover() {
	if h.pop != nil {
		return
	}

	h.title = appkit.BoldLabel("Service Health", healthTitleSize)
	h.refreshBtn = newStatusButton("Refresh", "Re-check service health", "Refresh service health", func() {
		h.s.RefreshHealth()
	})
	objc.Msg(h.refreshBtn, "setImage:", appkit.SymbolImage("arrow.clockwise", "Refresh"))
	objc.Msg(h.refreshBtn, "setImagePosition:", statusButtonImageLeading)

	spacer := appkit.NewView()
	appkit.SetHuggingPriority(spacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	appkit.SetCompressionResistance(spacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	header := appkit.HStack(8, h.title, spacer, h.refreshBtn)

	sep := objc.Msg(objc.New("NSBox"), "autorelease")
	objc.Msg(sep, "setBoxType:", boxTypeSeparator)
	appkit.UseAutoLayout(sep)

	h.body = appkit.VStack(healthRowSpacing, 0, header, sep)

	popW := appkit.UISize(healthPopWidth)
	root := appkit.NewView()
	appkit.AddFilling(root, h.body, healthPopInset)
	h.rootW = appkit.EqualConst(appkit.Anchor(root, "widthAnchor"), popW)
	appkit.Activate(h.rootW)
	h.root = root

	h.pop = appkit.NewPopover(root, popW, h.fittedHeight(), nil)
	if h.s.opts.Deterministic {
		h.pop.SetAnimates(false)
	}
}

func (h *healthSegment) toggle() {
	if h.pop != nil && h.pop.Shown() {
		h.pop.Close()

		return
	}

	if h.s.usageBar != nil && h.s.usageBar.pop != nil {
		h.s.usageBar.pop.Close()
	}

	h.ensurePopover()
	h.fitPopover()
	h.syncPopover(h.s.HealthSnapshot())
	h.pop.Show(h.button, appkit.EdgeMaxY)
}

func setHealthLabelFont(v objc.ID, size float64, bold bool) {
	if v == objc.Nil {
		return
	}

	if font := objc.Msg(v, "font"); font != objc.Nil {
		if got := objc.Send[float64](font, "pointSize"); math.Abs(got-size) <= 1e-6 {
			return
		}
	}

	sel := "systemFontOfSize:"
	if bold {
		sel = "boldSystemFontOfSize:"
	}

	objc.Msg(v, "setFont:", objc.Msg(objc.Cls("NSFont"), sel, size))
}

// fitPopover moves the popover's text, icons and size to the current
// interface size. An open popover's window is among those
// appkit.RescaleWindows visits, so visible controls may have moved
// already; setting target sizes guarded by pointSize avoids
// double-scaling while also updating hidden detail labels and constraints.
func (h *healthSegment) fitPopover() {
	if h.pop == nil {
		return
	}

	titleSize := appkit.UISize(healthTitleSize)
	bodySize := appkit.UISize(statusFontSize)
	iconSize := appkit.UISize(healthRowIconSize)
	popW := appkit.UISize(healthPopWidth)

	setHealthLabelFont(h.title, titleSize, true)
	setHealthLabelFont(h.refreshBtn, bodySize, false)

	iconCfg := objc.Msg(objc.Cls("NSImageSymbolConfiguration"), "configurationWithPointSize:weight:", iconSize, 0.0)
	for _, r := range h.rows {
		objc.Msg(r.iconW, "setConstant:", iconSize)
		objc.Msg(r.iconH, "setConstant:", iconSize)
		objc.Msg(r.icon, "setSymbolConfiguration:", iconCfg)

		setHealthLabelFont(r.name, bodySize, true)
		setHealthLabelFont(r.state, bodySize, false)
		setHealthLabelFont(r.detail, bodySize, false)
		setHealthLabelFont(r.fullError, bodySize, false)
	}

	objc.Msg(h.rootW, "setConstant:", popW)
	h.pop.SetSize(popW, h.fittedHeight())
}

// fittedHeight is the height the popover's content needs at its width.
func (h *healthSegment) fittedHeight() float64 {
	return objc.Send[appkit.Size](h.root, "fittingSize").Height
}

// rescaleUI fits an open popover to a new interface size after
// appkit.RescaleWindows; a closed one is fitted when it next shows.
func (h *healthSegment) rescaleUI() {
	if h != nil && h.pop != nil && h.pop.Shown() {
		h.fitPopover()
	}
}

func (h *healthSegment) refresh(snap app.HealthSnapshot) {
	if h == nil {
		return
	}

	overall := snap.Overall()
	st := healthIndicatorStyle(overall)
	img := appkit.SymbolImage(st.Symbol, overall.Label())
	objc.Msg(h.button, "setImage:", img)
	objc.Msg(h.button, "setContentTintColor:", appkit.SystemColor(st.Color))
	objc.Msg(h.button, "setToolTip:", objc.String(snap.ToolTip()))
	appkit.SetAccessibilityLabel(h.button, snap.AccessibilityLabel())

	// An issue gets a short text next to the icon; all fine is the bare dot.
	label, pos := snap.ShortLabel(), statusButtonImageLeading
	if label == "" {
		pos = statusButtonImageOnly
	}

	objc.Msg(h.button, "setTitle:", objc.String(label))
	objc.Msg(h.button, "setImagePosition:", pos)

	if h.pop != nil && h.pop.Shown() {
		h.syncPopover(snap)
	}
}

func (h *healthSegment) syncPopover(snap app.HealthSnapshot) {
	if h.pop == nil {
		return
	}

	h.snap = snap

	for len(h.rows) < len(snap.Services) {
		r := h.newHealthRow(len(h.rows))
		h.rows = append(h.rows, r)
		objc.Msg(h.body, "addArrangedSubview:", r.view)
		appkit.Activate(appkit.Equal(appkit.Anchor(r.view, "widthAnchor"), appkit.Anchor(h.body, "widthAnchor"), 0))
	}

	for len(h.rows) > len(snap.Services) {
		last := h.rows[len(h.rows)-1]
		h.rows = h.rows[:len(h.rows)-1]
		objc.Msg(h.body, "removeArrangedSubview:", last.view)
		objc.Msg(last.view, "removeFromSuperview")
	}

	for i, svc := range snap.Services {
		r := h.rows[i]
		st := healthRowStyle(svc.State)
		objc.Msg(r.icon, "setImage:", appkit.SymbolImage(st.Symbol, svc.State.Label()))
		objc.Msg(r.icon, "setContentTintColor:", appkit.SystemColor(st.Color))
		appkit.SetString(r.name, svc.Name)
		appkit.SetString(r.state, svc.State.Label())
		objc.Msg(r.state, "setTextColor:", appkit.SystemColor(st.Color))
		appkit.SetString(r.detail, svc.Detail)
		// An empty detail would leave a blank line under the row.
		appkit.SetHidden(r.detail, svc.Detail == "")
		appkit.SetHidden(r.fullError, svc.ProblemText() == "")
	}

	h.pop.SetSize(appkit.UISize(healthPopWidth), h.fittedHeight())
}

func (h *healthSegment) close() {
	if h == nil {
		return
	}

	if h.pop != nil {
		h.pop.Release()
		h.pop = nil
		h.root = objc.Nil
		h.rootW = objc.Nil
		h.body = objc.Nil
		h.title = objc.Nil
		h.refreshBtn = objc.Nil
		h.rows = nil
	}
}

type healthStyle struct {
	Symbol string
	Color  string
}

func healthIndicatorStyle(st app.HealthState) healthStyle {
	switch st {
	case app.HealthError:
		return healthStyle{Symbol: "xmark.octagon.fill", Color: "systemRedColor"}
	case app.HealthDegraded:
		return healthStyle{Symbol: "exclamationmark.triangle.fill", Color: "systemOrangeColor"}
	case app.HealthDisabled:
		return healthStyle{Symbol: "circle.fill", Color: "secondaryLabelColor"}
	case app.HealthOK:
		return healthStyle{Symbol: "circle.fill", Color: "systemGreenColor"}
	default:
		return healthStyle{Symbol: "circle.fill", Color: "systemGreenColor"}
	}
}

func healthRowStyle(st app.HealthState) healthStyle {
	switch st {
	case app.HealthError:
		return healthStyle{Symbol: "xmark.octagon.fill", Color: "systemRedColor"}
	case app.HealthDegraded:
		return healthStyle{Symbol: "exclamationmark.triangle.fill", Color: "systemOrangeColor"}
	case app.HealthDisabled:
		return healthStyle{Symbol: "minus.circle.fill", Color: "secondaryLabelColor"}
	case app.HealthOK:
		return healthStyle{Symbol: "checkmark.circle.fill", Color: "systemGreenColor"}
	default:
		return healthStyle{Symbol: "checkmark.circle.fill", Color: "systemGreenColor"}
	}
}

// HealthSnapshot returns the current health of BigQuery, bqpls, Compose,
// Autocomplete and Catalog. Main thread only.
func (a *App) HealthSnapshot() app.HealthSnapshot {
	bqSvc := app.BigQueryHealth(a.opts.Live, a.projects.state, a.settings.BillingProject, a.bqHealthErr)

	bqplsState, bqplsDetail := a.aggregateBQPLSHealth()
	bqplsSvc := app.BQPLSHealth(bqplsState, bqplsDetail)

	var composeSvc app.ServiceHealth
	if a.compose != nil {
		ci := a.compose.Health()
		composeSvc = app.ComposeHealth(ci.Disabled, ci.Fail, ci.ActiveName, ci.RunningCount)
	} else {
		composeSvc = app.ComposeHealth(true, "", "", 0)
	}

	kiroState := a.kiroState
	if kiroState == "" {
		if a.opts.Live {
			kiroState = "checking"
		} else {
			kiroState = "offline"
		}
	}

	detail := a.kiroDetail
	if p := a.ghost.problem(); a.opts.Live && p != "" {
		kiroState, detail = "error", p
	}
	autoSvc := app.AutocompleteHealth(bqplsSvc.State == app.HealthOK, kiroState, detail)

	catalogSvc := app.CatalogHealth(a.opts.Live, a.stores.Current().CatalogIndexStatus()) // nil-safe

	return app.HealthSnapshot{Services: []app.ServiceHealth{bqSvc, bqplsSvc, composeSvc, autoSvc, catalogSvc}}
}

func (a *App) aggregateBQPLSHealth() (state, detail string) {
	if len(a.windows) == 0 {
		return string(editor.ServerStarting), ""
	}

	worst := editor.ServerRunning
	worstDetail := ""

	for _, w := range a.windows {
		if w.Editor == nil || w.Editor.Bridge == nil {
			continue
		}

		st, det := w.Editor.Bridge.Health()
		switch st {
		case editor.ServerCrashed, editor.ServerStopped:
			return string(st), det
		case editor.ServerStarting:
			worst, worstDetail = st, det
		case editor.ServerRunning:
		}
	}

	return string(worst), worstDetail
}

// refreshAllHealth updates the health dot and any open health popover across
// all windows. Main thread only.
func (a *App) refreshAllHealth() {
	snap := a.HealthSnapshot()
	for _, s := range a.windows {
		if s.healthBar != nil {
			s.healthBar.refresh(snap)
		}
	}
}

// probeAutocomplete checks Kiro login availability off the main thread in live
// mode. In offline/fake mode it never touches user files on disk.
func (a *App) probeAutocomplete() {
	if !a.opts.Live {
		a.kiroState, a.kiroDetail = "offline", ""
		a.refreshAllHealth()

		return
	}

	if a.kiroProbing {
		return
	}

	a.kiroProbing = true
	if a.kiroState == "" {
		a.kiroState = "checking"
	}

	go func() {
		state, detail := checkKiroHealth()

		objc.Main(func() { // app-wide
			a.kiroProbing = false
			a.kiroState, a.kiroDetail = state, detail
			a.refreshAllHealth()
		})
	}()
}

func checkKiroHealth() (state, detail string) {
	src, err := kiroapi.DefaultSources()
	if err != nil {
		return "error", err.Error()
	}

	ctx, cancel := context.WithTimeout(context.Background(), healthProbeTimeout)
	defer cancel()

	tok, err := kiroapi.LoadToken(ctx, src)
	if err != nil {
		if errors.Is(err, kiroapi.ErrNoLogin) {
			return "no_login", ""
		}

		return "error", err.Error()
	}

	if !tok.Usable(time.Now(), 0) {
		return "expired", "Kiro login expired (run kiro-cli login)"
	}

	return "ready", "Kiro (" + tok.Source + ") ready"
}

// RefreshHealth re-probes BigQuery (in live mode) and Autocomplete in the
// background and updates every window's health indicator. While the
// project list waits between tries, it lists them again at once.
func (a *App) RefreshHealth() {
	a.probeAutocomplete()

	if a.opts.Live && a.opts.Backend != nil && !a.projects.state.Running {
		a.LoadProjects()
	} else {
		a.refreshAllHealth()
	}
}

// ToggleHealthPopover opens or closes the service health popover.
func (s *Shell) ToggleHealthPopover() {
	if s.healthBar != nil {
		s.healthBar.toggle()
	}
}

// HealthPopoverShown reports whether the service health popover is visible.
func (s *Shell) HealthPopoverShown() bool {
	return s.healthBar != nil && s.healthBar.pop != nil && s.healthBar.pop.Shown()
}

// HealthButton returns the status bar's service health indicator button.
func (s *Shell) HealthButton() objc.ID {
	if s.healthBar == nil {
		return objc.Nil
	}

	return s.healthBar.button
}

// ShowHealthSnapshot shows snap in the health indicator, as a refresh
// would (smoke checks: offline, every service is fine).
func (s *Shell) ShowHealthSnapshot(snap app.HealthSnapshot) { s.healthBar.refresh(snap) }
