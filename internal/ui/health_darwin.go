//go:build darwin

package ui

import (
	"context"
	"errors"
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
	healthProbeTimeout = 2 * time.Second
)

// healthRow holds the views for one service inside the health popover.
type healthRow struct {
	icon   objc.ID
	name   objc.ID
	state  objc.ID
	detail objc.ID
}

// healthSegment is the status bar's service health indicator dot and popover.
// Main thread only.
type healthSegment struct {
	s      *Shell
	button objc.ID
	pop    *appkit.Popover
	root   objc.ID // the popover's content view
	rows   []healthRow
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

func (h *healthSegment) ensurePopover() {
	if h.pop != nil {
		return
	}

	title := appkit.BoldLabel("Service Health", 12)
	refreshBtn := newStatusButton("Refresh", "Re-check service health", "Refresh service health", func() {
		h.s.RefreshHealth()
	})
	objc.Msg(refreshBtn, "setImage:", appkit.SymbolImage("arrow.clockwise", "Refresh"))
	objc.Msg(refreshBtn, "setImagePosition:", statusButtonImageLeading)

	spacer := appkit.NewView()
	appkit.SetHuggingPriority(spacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	appkit.SetCompressionResistance(spacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	header := appkit.HStack(8, title, spacer, refreshBtn)

	sep := objc.Msg(objc.New("NSBox"), "autorelease")
	objc.Msg(sep, "setBoxType:", boxTypeSeparator)
	appkit.UseAutoLayout(sep)

	serviceNames := []string{"BigQuery", "bqpls", "Compose", "Autocomplete"}
	h.rows = make([]healthRow, len(serviceNames))
	rowViews := make([]objc.ID, len(serviceNames))

	for i, name := range serviceNames {
		r := healthRow{
			icon:   objc.Msg(objc.Cls("NSImageView"), "imageViewWithImage:", appkit.SymbolImage("checkmark.circle.fill", "OK")),
			name:   appkit.BoldLabel(name, statusFontSize),
			state:  appkit.Label("OK", statusFontSize),
			detail: appkit.Label("", statusFontSize),
		}
		appkit.UseAutoLayout(r.icon)
		appkit.Activate(
			appkit.EqualConst(appkit.Anchor(r.icon, "widthAnchor"), healthRowIconSize),
			appkit.EqualConst(appkit.Anchor(r.icon, "heightAnchor"), healthRowIconSize),
		)

		objc.Msg(r.state, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
		objc.Msg(r.detail, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
		objc.Msg(r.detail, "setUsesSingleLineMode:", false)
		objc.Msg(r.detail, "setMaximumNumberOfLines:", int64(2))
		objc.Msg(r.detail, "setLineBreakMode:", lineBreakTruncatingTail)

		rowSpacer := appkit.NewView()
		appkit.SetHuggingPriority(rowSpacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
		appkit.SetCompressionResistance(rowSpacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

		topLine := appkit.HStack(6, r.icon, r.name, rowSpacer, r.state)
		rowBox := appkit.VStack(healthLineSpacing, 0, topLine, r.detail)
		h.rows[i] = r
		rowViews[i] = rowBox
	}

	stackItems := append([]objc.ID{header, sep}, rowViews...)
	body := appkit.VStack(healthRowSpacing, 0, stackItems...)

	root := appkit.NewView()
	appkit.AddFilling(root, body, healthPopInset)
	appkit.Activate(appkit.EqualConst(appkit.Anchor(root, "widthAnchor"), healthPopWidth))
	h.root = root

	h.pop = appkit.NewPopover(root, healthPopWidth, objc.Send[appkit.Size](root, "fittingSize").Height, nil)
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
	h.syncPopover(h.s.HealthSnapshot())
	h.pop.Show(h.button, appkit.EdgeMaxY)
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

	for i, svc := range snap.Services {
		if i >= len(h.rows) {
			break
		}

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
	}

	h.pop.SetSize(healthPopWidth, objc.Send[appkit.Size](h.root, "fittingSize").Height)
}

func (h *healthSegment) close() {
	if h == nil {
		return
	}

	if h.pop != nil {
		h.pop.Release()
		h.pop = nil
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

// HealthSnapshot returns the current health of BigQuery, bqpls, Compose and
// Autocomplete. Main thread only.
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

	autoSvc := app.AutocompleteHealth(bqplsSvc.State == app.HealthOK, kiroState, a.kiroDetail)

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
