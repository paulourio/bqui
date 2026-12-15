//go:build darwin

package ui

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// Status bar geometry.
const (
	statusBarHeight  = 24.0
	statusBarInset   = 12.0 // clears the window's rounded corners
	statusBarSpacing = 14.0 // between trailing segments
	boxTypeSeparator = int64(2)
	// NSLineBreakByTruncatingMiddle.
	lineBreakTruncatingMiddle uint64 = 5
	// billingResistance sits between the message (truncates first) and
	// the cost estimate (last).
	billingResistance float32 = 500
	// statusButtonImageLeading is NSImageLeading (2).
	statusButtonImageLeading int64 = 2
	// statusButtonImageOnly is NSImageOnly (1).
	statusButtonImageOnly int64 = 1
	// progressStyleSpinning is NSProgressIndicatorStyleSpinning (1).
	progressStyleSpinning uint64 = 1
	billingTip                   = "Billing project and location of the next run. Choose another project here; set the location in Settings."
)

// StatusBar is the strip along the bottom of the window: an app message
// on the leading side, segments (the cost estimate, the billing project)
// on the trailing side. Main thread only.
type StatusBar struct {
	View     objc.ID
	vimPill  *appkit.TintBox
	vimLabel objc.ID
	icon     objc.ID
	message  objc.ID
	trailing objc.ID
	cost     objc.ID
	billing  objc.ID // pull-down: billing project and location
	height   objc.ID // the bar's height constraint

	// The active run: a spinner and the Results pane's status text,
	// shown only while the run is going (SetRun). RunClicked runs when
	// the text is clicked.
	run        objc.ID // stack of runSpinner and runButton
	runSpinner objc.ID
	runButton  objc.ID
	RunClicked func()

	line app.StatusLine
	stop func() bool // stops the expiry timer (nil: none armed)
	// action runs when the user clicks actionText while it shows.
	action     func()
	actionText string
	now        func() time.Time
	after      func(d time.Duration, fn func()) (stop func() bool) // time.AfterFunc
	post       func(func())                                        // the window's main-thread dispatch
}

// afterFunc runs fn after d on its own goroutine (StatusBar.after).
func afterFunc(d time.Duration, fn func()) func() bool { return time.AfterFunc(d, fn).Stop }

// newStatusBar builds the bar; onBilling receives the billing pull-down
// when an item of it is chosen, and the expiry timer renders through post.
func newStatusBar(onBilling func(popup objc.ID), post func(func())) *StatusBar {
	b := &StatusBar{now: time.Now, after: afterFunc, post: post}

	b.View = appkit.NewView()
	appkit.SetAccessibilityGroup(b.View, "Status bar", "statusbar")

	sep := objc.Msg(objc.New("NSBox"), "autorelease") // see appkit.NewView
	objc.Msg(sep, "setBoxType:", boxTypeSeparator)
	appkit.UseAutoLayout(sep)

	b.vimPill = appkit.NewTintBox(4.0)
	b.vimLabel = appkit.Label("", statusFontSize-1)
	objc.Msg(b.vimLabel, "setFont:", appkit.UIFont(statusFontSize-1, 0.4, true))
	objc.Msg(b.vimLabel, "setUsesSingleLineMode:", true)
	objc.Msg(b.vimLabel, "setMaximumNumberOfLines:", int64(1))
	appkit.SetCompressionResistance(b.vimLabel, appkit.OrientHorizontal, appkit.PriorityRequired)
	appkit.SetHuggingPriority(b.vimLabel, appkit.OrientHorizontal, appkit.PriorityRequired)
	vimBox := objc.Msg(b.vimPill.View, "contentView")
	appkit.UseAutoLayout(b.vimLabel)
	objc.Msg(vimBox, "addSubview:", b.vimLabel)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(b.vimLabel, "leadingAnchor"), appkit.Anchor(vimBox, "leadingAnchor"), 6),
		appkit.Equal(appkit.Anchor(b.vimLabel, "trailingAnchor"), appkit.Anchor(vimBox, "trailingAnchor"), -6),
		appkit.Equal(appkit.Anchor(b.vimLabel, "topAnchor"), appkit.Anchor(vimBox, "topAnchor"), 1.5),
		appkit.Equal(appkit.Anchor(b.vimLabel, "bottomAnchor"), appkit.Anchor(vimBox, "bottomAnchor"), -1.5),
	)
	appkit.SetCompressionResistance(b.vimPill.View, appkit.OrientHorizontal, appkit.PriorityRequired)
	appkit.SetHuggingPriority(b.vimPill.View, appkit.OrientHorizontal, appkit.PriorityRequired)
	appkit.SetAccessibilityLabel(b.vimPill.View, "Vim mode")
	appkit.SetHidden(b.vimPill.View, true)

	b.icon = objc.Msg(objc.Cls("NSImageView"), "imageViewWithImage:", appkit.SymbolImage("exclamationmark.triangle.fill", "Warning"))
	appkit.SetHidden(b.icon, true)

	b.message = appkit.Label("", statusFontSize)
	click := objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSClickGestureRecognizer"), "alloc"), "initWithTarget:action:",
		objc.TargetFor(b.message, func(objc.ID) { b.Click() }), objc.Sel(objc.ActionSelector)), "autorelease")
	objc.Msg(b.message, "addGestureRecognizer:", click)
	objc.Msg(b.message, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	objc.Msg(b.message, "setUsesSingleLineMode:", true)
	objc.Msg(b.message, "setMaximumNumberOfLines:", int64(1))
	// A long message keeps its start and its end (often a file name or a
	// count); the tooltip has the full text.
	objc.Msg(b.message, "setLineBreakMode:", lineBreakTruncatingMiddle)
	appkit.SetCompressionResistance(b.message, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	appkit.SetHuggingPriority(b.message, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	lead := objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(b.vimPill.View, b.icon, b.message))
	objc.Release(b.vimPill.View) // the stack keeps it
	objc.Msg(lead, "setSpacing:", 4.0)
	objc.Msg(lead, "setDetachesHiddenViews:", true)
	appkit.UseAutoLayout(lead)

	b.trailing = objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array())
	objc.Msg(b.trailing, "setSpacing:", statusBarSpacing)
	objc.Msg(b.trailing, "setDetachesHiddenViews:", true)
	appkit.UseAutoLayout(b.trailing)

	b.newRunSegment()
	b.AddSegment(b.run)

	// The estimate truncates last: it gives way after the message.
	// Hidden until there is an estimate (SetCost).
	b.cost = appkit.Label("", statusFontSize)
	appkit.SetHidden(b.cost, true)
	objc.Msg(b.cost, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	objc.Msg(b.cost, "setToolTip:", objc.String(costToolTip))
	objc.Msg(b.cost, "setLineBreakMode:", lineBreakTruncatingTail)
	appkit.SetCompressionResistance(b.cost, appkit.OrientHorizontal, appkit.PriorityDefaultHigh)
	appkit.SetAccessibilityLabel(b.cost, "Cost estimate")
	b.AddSegment(b.cost)
	b.billing = newBillingPullDown(onBilling)
	b.AddSegment(b.billing)

	for _, v := range []objc.ID{sep, lead, b.trailing} {
		objc.Msg(b.View, "addSubview:", v)
	}

	v := b.View
	b.height = appkit.EqualConst(appkit.Anchor(v, "heightAnchor"), math.Ceil(appkit.UISize(statusBarHeight)))
	appkit.Activate(
		b.height,
		appkit.Equal(appkit.Anchor(sep, "topAnchor"), appkit.Anchor(v, "topAnchor"), 0),
		appkit.Equal(appkit.Anchor(sep, "leadingAnchor"), appkit.Anchor(v, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(sep, "trailingAnchor"), appkit.Anchor(v, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(lead, "leadingAnchor"), appkit.Anchor(v, "leadingAnchor"), statusBarInset),
		appkit.Equal(appkit.Anchor(lead, "centerYAnchor"), appkit.Anchor(v, "centerYAnchor"), 0),
		appkit.LessOrEqual(appkit.Anchor(lead, "trailingAnchor"), appkit.Anchor(b.trailing, "leadingAnchor"), -statusBarSpacing),
		appkit.Equal(appkit.Anchor(b.trailing, "trailingAnchor"), appkit.Anchor(v, "trailingAnchor"), -statusBarInset),
		appkit.Equal(appkit.Anchor(b.trailing, "centerYAnchor"), appkit.Anchor(v, "centerYAnchor"), 0),
	)

	return b
}

// PostAction shows m like Post; clicking it runs action while it shows.
func (b *StatusBar) PostAction(m app.StatusMessage, action func()) {
	b.Post(m)
	b.action, b.actionText = action, m.Text
	objc.Msg(b.message, "setToolTip:", objc.String(m.Text+" (click to open)"))
}

// Click runs the shown message's action, if it has one.
func (b *StatusBar) Click() {
	if m, ok := b.line.Current(b.now()); ok && b.action != nil && m.Text == b.actionText {
		b.action()
	}
}

// Post shows m, replacing the message shown, and arms the one timer
// that clears it when it expires.
func (b *StatusBar) Post(m app.StatusMessage) {
	b.action, b.actionText = nil, ""
	b.line.Post(m, b.now())
	b.render()

	if b.stop != nil {
		b.stop()
		b.stop = nil
	}

	if until, ok := b.line.Deadline(); ok {
		b.stop = b.after(until.Sub(b.now()), func() { b.post(b.render) })
	}
}

// Clear removes the shown message.
func (b *StatusBar) Clear() {
	b.line.Clear()
	b.render()
}

// Posted counts the messages ever posted (tests: Recent is capped).
func (b *StatusBar) Posted() uint64 { return b.line.Posted() }

// Retract removes the shown message if its text is text: a hint that no
// longer applies.
func (b *StatusBar) Retract(text string) {
	if b.line.Retract(text) {
		b.render()
	}
}

// render draws the message shown now, or nothing once it expired. It is
// idempotent, so a stale timer firing is harmless.
func (b *StatusBar) render() {
	m, ok := b.line.Current(b.now())

	appkit.SetString(b.message, m.Text)
	objc.Msg(b.message, "setToolTip:", objc.String(m.Text))

	// An empty label would be a blank stop for VoiceOver.
	appkit.SetHidden(b.message, !ok)

	color, icon := "secondaryLabelColor", ""

	switch m.Level {
	case app.StatusWarning:
		color, icon = "labelColor", "warning"
	case app.StatusError:
		color, icon = "labelColor", "error"
	case app.StatusInfo, app.StatusProgress:
	}

	objc.Msg(b.message, "setTextColor:", appkit.SystemColor(color))
	appkit.SetHidden(b.icon, !ok || icon == "")

	// Hovering the icon explains it; VoiceOver hears its kind only, since
	// the message next to it reads the text.
	if ok && icon == "error" {
		objc.Msg(b.icon, "setImage:", appkit.SymbolImage("xmark.octagon.fill", "Error"))
		objc.Msg(b.icon, "setContentTintColor:", appkit.SystemColor("systemRedColor"))
		objc.Msg(b.icon, "setToolTip:", objc.String("Error: "+m.Text))
		appkit.SetAccessibilityLabel(b.icon, "Error")
	} else if ok && icon == "warning" {
		objc.Msg(b.icon, "setImage:", appkit.SymbolImage("exclamationmark.triangle.fill", "Warning"))
		objc.Msg(b.icon, "setContentTintColor:", appkit.SystemColor("systemOrangeColor"))
		objc.Msg(b.icon, "setToolTip:", objc.String("Warning: "+m.Text))
		appkit.SetAccessibilityLabel(b.icon, "Warning")
	}
}

// Message returns the message shown now (zero when none).
func (b *StatusBar) Message() app.StatusMessage {
	m, _ := b.line.Current(b.now())

	return m
}

// Recent returns the last messages posted, oldest first.
func (b *StatusBar) Recent() []app.StatusMessage { return b.line.Recent() }

// MessageView returns the message label (checks).
func (b *StatusBar) MessageView() objc.ID { return b.message }

// IconView returns the warning or error icon (checks).
func (b *StatusBar) IconView() objc.ID { return b.icon }

// TrailingView returns the stack holding the trailing segments (checks).
func (b *StatusBar) TrailingView() objc.ID { return b.trailing }

// VimPillView returns the leading Vim mode pill container (tests).
func (b *StatusBar) VimPillView() objc.ID {
	if b == nil || b.vimPill == nil {
		return objc.Nil
	}

	return b.vimPill.View
}

// VimStatusText returns the Vim mode pill's visible text, or "" when hidden.
func (b *StatusBar) VimStatusText() string {
	if b == nil || b.vimPill == nil || b.vimPill.View == objc.Nil || objc.Send[bool](b.vimPill.View, "isHidden") {
		return ""
	}

	return appkit.StringValue(b.vimLabel)
}

// SetVimStatus updates the leading Vim mode pill and hides it when mode is "".
func (b *StatusBar) SetVimStatus(mode, pending string) {
	if b == nil || b.vimPill == nil || b.vimPill.View == objc.Nil {
		return
	}

	if mode == "" {
		appkit.SetString(b.vimLabel, "")
		appkit.SetHidden(b.vimPill.View, true)

		return
	}

	text := mode
	if pending != "" {
		text += " " + pending
	}

	colorName := "systemBlueColor"

	switch {
	case mode == "INSERT":
		colorName = "systemGreenColor"
	case mode == "VISUAL" || mode == "V-LINE" || mode == "V-BLOCK" || strings.HasPrefix(mode, "VISUAL "):
		colorName = "systemPurpleColor"
	case mode == "HINTS" || mode == "HOP":
		colorName = "systemOrangeColor"
	case mode == "REPLACE":
		colorName = "systemRedColor"
	case mode == "NAV" || mode == "WINDOW" || strings.HasPrefix(mode, "NAV "):
		colorName = "systemTealColor"
	}

	b.vimPill.SetColors(appkit.SystemColor(colorName), true, 0.16)
	objc.Msg(b.vimLabel, "setTextColor:", appkit.SystemColor("labelColor"))
	appkit.SetString(b.vimLabel, text)
	appkit.SetHidden(b.vimPill.View, false)
}

// newBillingPullDown builds the borderless pull-down naming the billing
// project and location.
func newBillingPullDown(onPick func(popup objc.ID)) objc.ID {
	p := objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSPopUpButton"), "alloc"),
		"initWithFrame:pullsDown:", appkit.MakeRect(0, 0, 0, 0), true), "autorelease") // see appkit.NewView
	objc.Msg(p, "setBordered:", false)
	objc.Msg(p, "setControlSize:", controlSizeSmall)
	objc.Msg(p, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", appkit.UISize(statusFontSize)))
	objc.Msg(p, "setAutoenablesItems:", false)
	objc.Msg(p, "setToolTip:", objc.String(billingTip))

	if cell := objc.Msg(p, "cell"); cell != objc.Nil {
		objc.Msg(cell, "setLineBreakMode:", lineBreakTruncatingTail)
	}

	appkit.SetCompressionResistance(p, appkit.OrientHorizontal, billingResistance)
	appkit.SetAccessibilityLabel(p, "Billing project")

	if onPick != nil {
		objc.Msg(p, "setTarget:", objc.TargetFor(p, func(objc.ID) { onPick(p) }))
		objc.Msg(p, "setAction:", objc.Sel(objc.ActionSelector))
	}

	return p
}

// SetBillingMenu fills the billing pull-down. Its first item is the
// title it shows; when that item warns (no billing project), the
// pull-down shows the warning sign and its tooltip explains it.
func (b *StatusBar) SetBillingMenu(items []app.ProjectMenuItem) {
	fillProjectMenu(b.billing, items)

	tip := billingTip
	if len(items) > 0 && items[0].Warning {
		tip = items[0].ToolTip
	}

	objc.Msg(b.billing, "setToolTip:", objc.String(tip))
}

// BillingView returns the billing pull-down.
func (b *StatusBar) BillingView() objc.ID { return b.billing }

// CostView returns the cost estimate label.
func (b *StatusBar) CostView() objc.ID { return b.cost }

// costToolTip is the cost estimate's tooltip when the estimate has none
// of its own.
const costToolTip = "Estimated bytes processed (bqpls dry run)"

// SetCost updates the cost estimate label, applying warning color and
// accessibility text when d.Warning is set (cost jump >10× or missing
// required partition filter). Without an estimate (d.Text "") the label
// is hidden, and the stack closes the gap.
func (b *StatusBar) SetCost(d app.CostDisplay) {
	appkit.SetString(b.cost, d.Text)
	appkit.SetHidden(b.cost, d.Text == "")

	tip := d.ToolTip
	if tip == "" {
		tip = costToolTip
	}

	objc.Msg(b.cost, "setToolTip:", objc.String(tip))

	if d.Warning {
		objc.Msg(b.cost, "setTextColor:", appkit.SystemColor("systemOrangeColor"))
		appkit.SetAccessibilityLabel(b.cost, "Cost warning")
	} else {
		objc.Msg(b.cost, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
		appkit.SetAccessibilityLabel(b.cost, "Cost estimate")
	}
}

// newRunSegment builds the active run's segment, hidden until SetRun
// shows a run.
func (b *StatusBar) newRunSegment() {
	b.runSpinner = objc.Msg(objc.Msg(objc.Cls("NSProgressIndicator"), "alloc"), "initWithFrame:", appkit.MakeRect(0, 0, 0, 0))
	objc.Msg(b.runSpinner, "autorelease")
	objc.Msg(b.runSpinner, "setStyle:", progressStyleSpinning)
	objc.Msg(b.runSpinner, "setControlSize:", controlSizeSmall)
	objc.Msg(b.runSpinner, "setIndeterminate:", true)
	objc.Msg(b.runSpinner, "setDisplayedWhenStopped:", false)
	appkit.UseAutoLayout(b.runSpinner)

	side := math.Ceil(appkit.UISize(statusFontSize))
	appkit.Activate(
		appkit.EqualConst(appkit.Anchor(b.runSpinner, "widthAnchor"), side),
		appkit.EqualConst(appkit.Anchor(b.runSpinner, "heightAnchor"), side),
	)

	b.runButton = newStatusButton("", "", "Query status", func() {
		if b.RunClicked != nil {
			b.RunClicked()
		}
	})
	objc.Msg(objc.Msg(b.runButton, "cell"), "setLineBreakMode:", lineBreakTruncatingTail)
	// A long status gives way after the message, before the estimate.
	appkit.SetCompressionResistance(b.runButton, appkit.OrientHorizontal, appkit.PriorityDefaultLow+1)
	appkit.UseAutoLayout(b.runButton)

	b.run = objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(b.runSpinner, b.runButton))
	objc.Msg(b.run, "setSpacing:", 4.0)
	appkit.SetHidden(b.run, true)
}

// SetRun shows the shown run's status text while the run is going
// (running or loading its rows) and hides the segment otherwise. The text
// is the Results pane's (ResultsPane.onStatus), so the bar, Results and
// JSON say the same.
func (b *StatusBar) SetRun(text string, st app.RunState) {
	going := text != "" && (st == app.RunRunning || st == app.RunFetching)

	if going {
		objc.Msg(b.runButton, "setTitle:", objc.String(text))
		objc.Msg(b.runButton, "setToolTip:", objc.String(text+"\nClick to show the results."))
	}

	if going == !objc.Send[bool](b.run, "isHidden") {
		return
	}

	appkit.SetHidden(b.run, !going)

	if going {
		objc.Msg(b.runSpinner, "startAnimation:", objc.Nil)
	} else {
		objc.Msg(b.runSpinner, "stopAnimation:", objc.Nil)
	}
}

// RunView returns the active run's segment (checks).
func (b *StatusBar) RunView() objc.ID { return b.run }

// RunText returns the active run's text, "" while the segment is hidden
// (checks).
func (b *StatusBar) RunText() string {
	if objc.Send[bool](b.run, "isHidden") {
		return ""
	}

	return objc.GoString(objc.Msg(b.runButton, "title"))
}

// newStatusButton creates a borderless small NSButton for a clickable status
// bar segment (usage summary, service health).
func newStatusButton(title, tip, axLabel string, onClick func()) objc.ID {
	btn := objc.Msg(objc.Msg(objc.Cls("NSButton"), "alloc"), "initWithFrame:", appkit.MakeRect(0, 0, 0, 0))
	objc.Msg(btn, "autorelease")
	objc.Msg(btn, "setBordered:", false)
	objc.Msg(btn, "setControlSize:", controlSizeSmall)
	objc.Msg(btn, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", appkit.UISize(statusFontSize)))
	objc.Msg(btn, "setTitle:", objc.String(title))
	objc.Msg(btn, "setContentTintColor:", appkit.SystemColor("secondaryLabelColor"))

	if tip != "" {
		objc.Msg(btn, "setToolTip:", objc.String(tip))
	}

	if axLabel != "" {
		appkit.SetAccessibilityLabel(btn, axLabel)
	}

	if onClick != nil {
		objc.Msg(btn, "setTarget:", objc.TargetFor(btn, func(objc.ID) { onClick() }))
		objc.Msg(btn, "setAction:", objc.Sel(objc.ActionSelector))
	}

	return btn
}

// insertNextTo puts v among the trailing segments right before anchor,
// or right after it when after is set; the order the segments are
// built in does not matter.
func (b *StatusBar) insertNextTo(v, anchor objc.ID, after bool) {
	idx := slices.Index(objc.ArrayItems(objc.Msg(b.trailing, "arrangedSubviews")), anchor)
	if after {
		idx++
	}

	appkit.UseAutoLayout(v)
	objc.Msg(b.trailing, "insertArrangedSubview:atIndex:", v, int64(idx))
}

// AddSegment appends a view to the trailing segments.
func (b *StatusBar) AddSegment(v objc.ID) {
	appkit.UseAutoLayout(v)
	objc.Msg(b.trailing, "addArrangedSubview:", v)
}

// windowRoot puts the window's split views above the status bar, which
// spans the whole window width. The outer split's controller becomes a
// child of the window's content view controller, which forwards Show/Hide
// Sidebar and Show/Hide Inspector to it from outside the split (the bar).
func (s *Shell) windowRoot(split objc.ID) objc.ID {
	root := appkit.NewView()
	top := objc.Msg(split, "view")
	appkit.UseAutoLayout(top)
	objc.Msg(root, "addSubview:", top)
	objc.Msg(root, "addSubview:", s.Bar.View)

	bar := s.Bar.View
	appkit.Activate(
		appkit.Equal(appkit.Anchor(top, "topAnchor"), appkit.Anchor(root, "topAnchor"), 0),
		appkit.Equal(appkit.Anchor(top, "leadingAnchor"), appkit.Anchor(root, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(top, "trailingAnchor"), appkit.Anchor(root, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(top, "bottomAnchor"), appkit.Anchor(bar, "topAnchor"), 0),
		appkit.Equal(appkit.Anchor(bar, "leadingAnchor"), appkit.Anchor(root, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(bar, "trailingAnchor"), appkit.Anchor(root, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(bar, "bottomAnchor"), appkit.Anchor(root, "bottomAnchor"), 0),
	)

	return appkit.RootViewController(root, split)
}

// status shows an informational app message. Errors go through fail.
func (s *Shell) status(msg string) {
	s.post(app.NewStatus(app.StatusInfo, msg))
}

// notifyError shows an error message in the status bar without replacing
// the results grid with a problem banner.
func (s *Shell) notifyError(msg string) {
	if s != nil {
		s.post(app.NewStatus(app.StatusError, msg))
	}
}

// fail shows an app error, what failed ("" for none) and why, in the
// results banner, with its summary in the status bar (see problem).
// No-op on a nil Shell (panes built without a window).
func (s *Shell) fail(what string, err error) {
	if s != nil {
		s.problem(app.ExplainFailure(what, err))
	}
}

// failText is fail for a failure the app detects itself, with no error
// value (revive's error-strings rule forbids capitalised errors.New).
func (s *Shell) failText(text string) {
	if s != nil {
		s.problem(app.Problem{Title: app.GenericProblemTitle, Detail: text})
	}
}

// problem shows an app error in the results pane's banner. The bar
// shows its title for 30 s, replacing any stale progress, and points at
// Results when another tab hides the banner. A warning-class problem
// (pr.Warning) is a warning in the bar too.
func (s *Shell) problem(pr app.Problem) {
	if s.Bar != nil {
		text := pr.Summary()
		if s.tabs != nil && s.SelectedTab() != TabResults {
			text += " (details in Results)"
		}

		level := app.StatusError
		if pr.Warning {
			level = app.StatusWarning
		}

		s.Bar.Post(app.NewStatus(level, text))
	}

	s.Results.ShowProblem(pr)
}

// progress shows work under way until its outcome replaces it; only work
// that always posts an outcome uses it.
func (s *Shell) progress(msg string) { s.post(app.NewStatus(app.StatusProgress, msg)) }

// warn shows something the user should fix (30 s).
func (s *Shell) warn(msg string) { s.post(app.NewStatus(app.StatusWarning, msg)) }

func (s *Shell) post(m app.StatusMessage) {
	if s.Bar == nil { // panes built without a window (unit tests)
		fmt.Fprintln(os.Stderr, "bqui:", m.Text)

		return
	}

	// A new outcome or warning supersedes an earlier app error; progress
	// ticks (an export) do not hide it.
	if s.Results != nil && m.Level != app.StatusProgress {
		s.Results.ClearProblem()
	}

	s.Bar.Post(m)
}

// Message returns the app message the status bar shows now (smoke
// checks).
func (s *Shell) Message() app.StatusMessage { return s.Bar.Message() }

// LastMessages returns the last app messages posted to the status bar,
// oldest first (smoke checks: a message may expire before it is read).
func (s *Shell) LastMessages() []app.StatusMessage { return s.Bar.Recent() }

// BillingPicker returns the status bar's billing pull-down (smoke checks).
func (s *Shell) BillingPicker() objc.ID { return s.Bar.BillingView() }
