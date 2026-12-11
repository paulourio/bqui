//go:build darwin

package smoke

import (
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

// statusBarResult captures where app messages go (the status bar, or the
// results banner for errors) and that the full-width bar leaves the
// window's split views working.
type statusBarResult struct {
	Message           app.StatusMessage
	IconHidden        bool
	RunStatus, After  string            // the results status before and after
	AXValue           string            // what VoiceOver reads for the message
	ErrBanner         bool              // the app error opened the results banner
	ErrDetail         string            // the banner's detail
	ErrBar            app.StatusMessage // the bar's message meanwhile (the error's summary)
	ErrIcon           bool              // the bar's error icon shows
	ErrCleared        bool              // the next app message hid that banner
	LayoutErrs        []string
	Tracking          []string // tracking separators not following the outer split
	Toggled, Restored bool     // Show/Hide Sidebar / Inspector through the responder chain
	ToggleDetail      string
	Billing           billingResult
	Usage             usageSmokeResult
	Health            healthSmokeResult
	CostWarn          costWarnSmokeResult
}

type usageSmokeResult struct {
	Label  string
	Days   int
	Jobs   int64
	SlotMs int64
	Opened bool
	Closed bool
}

type healthSmokeResult struct {
	Services  []string
	Opened    bool
	Closed    bool
	ToolTip   string // the indicator's tooltip
	Title     string // the indicator's text
	WantTitle string // the snapshot's short label
}

type costWarnSmokeResult struct {
	PendingWarn bool // an offline bound against a dry-run baseline warned
	JumpText    string
	JumpWarn    bool
	PartText    string
	PartWarn    bool
	ClearedWarn bool
	EmptyShown  bool     // the cost segment shows without an estimate
	EmptyTexts  []string // the trailing segments' texts meanwhile
	ShownAfter  bool     // the segment shows again with an estimate
	AXShown     bool     // the accessibility tree has it as "Cost estimate" then
}

// billingResult captures the status bar's billing pull-down.
type billingResult struct {
	Title, TitleEU, TitleBack string      // the shown title: location "", "EU", then "" again
	Projects, Choices         []string    // the pull-down's projects and the shell's choices
	Checked                   []string    // checked items
	Picked, Shown             string      // billing project and title after a pick
	Back                      string      // billing project after picking the old one again
	Warn                      billingLook // the pull-down without a billing project
	Set                       billingLook // and with one again
}

// billingLook is how the billing pull-down shows the billing project.
type billingLook struct {
	Title, ToolTip string
	Image          bool // the title item has an image (the warning sign)
	Template       bool // that image is a template (tinted like text)
}

// lookOf reads the billing pull-down's title item and tooltip.
func lookOf(p objc.ID) billingLook {
	item := objc.Msg(p, "itemAtIndex:", int64(0))
	img := objc.Msg(item, "image")

	return billingLook{
		Title:    objc.GoString(objc.Msg(item, "title")),
		ToolTip:  objc.GoString(objc.Msg(p, "toolTip")),
		Image:    img != objc.Nil,
		Template: img != objc.Nil && objc.Send[bool](img, "isTemplate"),
	}
}

func statusBarFlow(s *ui.Shell) statusBarResult {
	var r statusBarResult

	onMain(func() {
		r.RunStatus = s.Status()
		s.RunSQL("  \n")
		r.Message, r.After = s.Message(), s.Status()
		r.IconHidden = !appkit.IsVisible(s.Bar.IconView())
		msg := s.Bar.MessageView()
		r.AXValue = objc.GoString(objc.Msg(objc.Msg(msg, "accessibilityValue"), "description"))

		s.AddProject("not a project")
		r.ErrBanner = s.Results.Banner.Visible()
		_, r.ErrDetail, _ = s.Results.Banner.Text()
		r.ErrBar, r.ErrIcon = s.Message(), appkit.IsVisible(s.Bar.IconView())

		s.RunSQL("  \n")
		r.ErrCleared = !s.Results.Banner.Visible()

		s.Bar.Post(app.NewStatus(app.StatusInfo, strings.Repeat("A long status bar message. ", 15)))
		// A long run status beside it, and an estimate after it: the run
		// segment must fit between them.
		s.Bar.SetRun("Running… 12 s · 3/5 stages · slot 45 s · bquxjob_"+strings.Repeat("5e1c2b3a", 8), app.RunRunning)
		s.Bar.SetCost(app.CostDisplay{Text: "1.2 GB"})
		layoutWindow(s.Window)
		r.LayoutErrs = checkStatusBar(s)
		r.Tracking = checkTrackingSeparators(s)
		s.Bar.SetRun("", app.RunDone)
		s.Bar.SetCost(app.CostDisplay{})
	})

	r.Toggled, r.Restored, r.ToggleDetail = toggleSidePanes(s)
	onMain(func() {
		r.Billing = billingFlow(s)
		r.Usage = usageFlow(s)
		r.Health = healthFlow(s)
		r.CostWarn = costWarnFlow(s)
	})

	return r
}

func usageFlow(s *ui.Shell) usageSmokeResult {
	sum := s.UsageSummary()
	r := usageSmokeResult{
		Label:  s.UsageLabel(),
		Days:   len(sum.Days),
		Jobs:   sum.TodayJobs,
		SlotMs: sum.TodaySlotMs,
	}

	s.ToggleUsagePopover()
	r.Opened = s.UsagePopoverShown()
	s.ToggleUsagePopover()
	r.Closed = !s.UsagePopoverShown()

	return r
}

func healthFlow(s *ui.Shell) healthSmokeResult {
	snap := s.HealthSnapshot()
	names := make([]string, len(snap.Services))

	for i, svc := range snap.Services {
		names[i] = svc.Name
	}

	btn := s.HealthButton()
	r := healthSmokeResult{
		Services:  names,
		ToolTip:   objc.GoString(objc.Msg(btn, "toolTip")),
		Title:     objc.GoString(objc.Msg(btn, "title")),
		WantTitle: snap.ShortLabel(),
	}
	s.ToggleHealthPopover()
	r.Opened = s.HealthPopoverShown()
	s.ToggleHealthPopover()
	r.Closed = !s.HealthPopoverShown()

	return r
}

func costWarnFlow(s *ui.Shell) costWarnSmokeResult {
	uri := "file:///smoke-cost-warn.sql"
	if p := s.Workspace.DocPath(); p != "" {
		uri = (&url.URL{Scheme: "file", Path: filepath.ToSlash(p)}).String()
	} else if s.Editor != nil {
		if active := s.Editor.ActiveURI(); active != "" {
			uri = active
		}
	}
	var r costWarnSmokeResult

	// Without an estimate the segment goes, with no placeholder left.
	s.Bar.SetCost(app.CostDisplay{})
	r.EmptyShown = appkit.IsVisible(s.Cost)
	r.EmptyTexts = appkit.VisibleTexts(s.Bar.TrailingView())

	s.ApplyCost(app.DocCost{
		URI:                 uri,
		TotalBytesProcessed: 1 << 30,
		Statements:          []app.CostStatement{{Label: "Est. 1.00 GiB ($0.01)", Source: "dry_run", BytesProcessed: 1 << 30}},
	})
	// bqpls' offline bound while the edit's dry run is pending: whole
	// tables, no pruning, so it must not count as a jump.
	s.ApplyCost(app.DocCost{
		URI:                 uri,
		TotalBytesProcessed: 200 << 30,
		Source:              "offline",
		Statements:          []app.CostStatement{{Label: "Est. ≤ 200 GiB ($1.22)", Source: "offline", BytesProcessed: 200 << 30}},
	})
	r.PendingWarn = s.CostDisplay().Warning
	s.ApplyCost(app.DocCost{
		URI:                 uri,
		TotalBytesProcessed: 200 << 30,
		Statements:          []app.CostStatement{{Label: "Est. 200 GiB ($1.22)", Source: "dry_run", BytesProcessed: 200 << 30}},
	})
	r.JumpText, r.JumpWarn = s.CostText(), s.CostDisplay().Jump

	s.ApplyCost(app.DocCost{
		URI:                 uri,
		TotalBytesProcessed: 1 << 30,
		Statements:          []app.CostStatement{{Label: "Est. 1.00 GiB ($0.01)", Source: "dry_run", BytesProcessed: 1 << 30}},
	})
	s.ApplyPartitionFilter(uri, []string{"Table events requires a filter on dt"})
	r.PartText, r.PartWarn = s.CostText(), s.CostDisplay().MissingPartitionFilter

	s.ApplyPartitionFilter(uri, nil)
	r.ClearedWarn = !s.CostDisplay().Warning
	r.ShownAfter = appkit.IsVisible(s.Cost)
	r.AXShown = appkit.AXTree(s.Window).Find(func(n *appkit.AXNode) bool {
		return n.Role == "AXStaticText" && n.Label == "Cost estimate"
	}) != nil

	return r
}

const smokeBarProject = "smoke-bar-project"

// billingFlow reads the billing pull-down, changes the location, and
// picks a project from it the way a click does (never performClick:,
// which would open the menu modally). It leaves the billing project,
// location and sidebar section as it found them.
func billingFlow(s *ui.Shell) billingResult {
	var r billingResult

	p := s.BillingPicker()
	title := func() string { return objc.GoString(objc.Msg(objc.Msg(p, "itemAtIndex:", int64(0)), "title")) }
	// What choosing an item does, without opening the menu.
	pick := func(project string) {
		i := objc.Send[int64](p, "indexOfItemWithTitle:", objc.String(project))
		objc.Msg(objc.Msg(p, "menu"), "performActionForItemAtIndex:", i)
	}

	r.Title, r.Choices = title(), s.ProjectChoices()

	for i, it := range objc.ArrayItems(objc.Msg(p, "itemArray")) {
		name := objc.GoString(objc.Msg(it, "title"))
		if i > 0 && objc.Send[int64](it, "tag") == int64(app.PickProject) && objc.Send[bool](it, "isEnabled") {
			r.Projects = append(r.Projects, name)
		}

		if objc.Send[int64](it, "state") == 1 {
			r.Checked = append(r.Checked, name)
		}
	}

	_ = s.ApplyPreferences(store.PreferenceText{Location: "EU"})
	r.TitleEU = title()
	_ = s.ApplyPreferences(store.PreferenceText{}) // as the prefs flow left it
	r.TitleBack = title()

	prev, old := s.SidebarSection(), s.BillingProject()
	s.AddProject(smokeBarProject) // pins it: now a choice
	pick(smokeBarProject)
	r.Picked = s.BillingProject()
	r.Shown = title()

	pick(old)
	s.UnpinProject(smokeBarProject)
	s.SelectSidebar(prev)
	r.Back = s.BillingProject()

	// The menu a shell without a billing project shows (the app never
	// clears the setting), then the shell's own again.
	s.Bar.SetBillingMenu(app.ProjectMenu(app.ProjectMenuInput{Choices: s.ProjectChoices()}))
	r.Warn = lookOf(p)
	_ = s.ApplyPreferences(store.PreferenceText{}) // rebuilds the menu
	r.Set = lookOf(p)

	return r
}

// nextSegment is the frame of the first visible segment after v, in
// window coordinates. The estimate hides without one, and a hidden
// segment keeps a stale frame, so the next visible one bounds v; with
// none, the bar's trailing edge does.
func nextSegment(bar *ui.StatusBar, v objc.ID) appkit.Rect {
	after := false

	for _, seg := range objc.ArrayItems(objc.Msg(bar.TrailingView(), "arrangedSubviews")) {
		switch {
		case seg == v:
			after = true
		case after && appkit.IsVisible(seg):
			return appkit.ViewFrameIn(seg, objc.Nil)
		}
	}

	f := appkit.ViewFrameIn(bar.View, objc.Nil)

	return appkit.MakeRect(f.Origin.X+f.Size.Width, f.Origin.Y, 0, f.Size.Height)
}

// checkStatusBar verifies the bar spans the window's bottom edge under
// the split views, and that a long message stays on one line clear of the
// trailing segments.
func checkStatusBar(s *ui.Shell) []string {
	var errs []string

	cv := objc.Msg(s.Window, "contentView")
	win := appkit.ViewFrameIn(cv, objc.Nil)
	bar := appkit.ViewFrameIn(s.Bar.View, objc.Nil)
	split := appkit.ViewFrameIn(objc.Msg(s.Split, "view"), objc.Nil)

	// Window coordinates grow upward.
	if math.Abs(bar.Origin.X-win.Origin.X) > 0.5 || math.Abs(bar.Size.Width-win.Size.Width) > 0.5 || math.Abs(bar.Origin.Y-win.Origin.Y) > 0.5 {
		errs = append(errs, fmt.Sprintf("bar %+v not along the bottom of the window %+v", bar, win))
	}

	if math.Abs(split.Origin.Y-(bar.Origin.Y+bar.Size.Height)) > 0.5 || math.Abs(split.Size.Width-win.Size.Width) > 0.5 {
		errs = append(errs, fmt.Sprintf("split views %+v not right above the bar %+v", split, bar))
	}

	msg := s.Bar.MessageView()
	m := appkit.ViewFrameIn(msg, objc.Nil)
	trail := appkit.ViewFrameIn(s.Bar.TrailingView(), objc.Nil)

	// An empty message cannot wrap, and MeasureText gives it a smaller
	// height than one line of text: only a message with text is checked.
	if one := appkit.MeasureText(msg, 0).Height; appkit.StringValue(msg) != "" && m.Size.Height > one+2.5 {
		errs = append(errs, fmt.Sprintf("message height %.1f > one line %.1f", m.Size.Height, one))
	}

	if m.Origin.X+m.Size.Width > trail.Origin.X+0.5 || m.Origin.X < bar.Origin.X || trail.Origin.X+trail.Size.Width > bar.Origin.X+bar.Size.Width+0.5 {
		errs = append(errs, fmt.Sprintf("message %+v and segments %+v overlap or leave the bar %+v", m, trail, bar))
	}

	if run := s.Bar.RunView(); appkit.IsVisible(run) {
		rf, next := appkit.ViewFrameIn(run, objc.Nil), nextSegment(s.Bar, run)

		switch {
		case rf.Size.Width < 40:
			errs = append(errs, fmt.Sprintf("run segment %+v squeezed out", rf))
		case rf.Origin.Y < bar.Origin.Y-0.5 || rf.Origin.Y+rf.Size.Height > bar.Origin.Y+bar.Size.Height+0.5:
			errs = append(errs, fmt.Sprintf("run segment %+v taller than the bar %+v", rf, bar))
		case rf.Origin.X < m.Origin.X+m.Size.Width-0.5 || rf.Origin.X+rf.Size.Width > next.Origin.X+0.5:
			errs = append(errs, fmt.Sprintf("run segment %+v overlaps the message %+v or the next segment %+v", rf, m, next))
		}
	}

	return errs
}

// checkTrackingSeparators lists the toolbar's tracking separators that
// do not follow the outer split's sidebar (divider 0) and inspector
// (divider 1) dividers.
func checkTrackingSeparators(s *ui.Shell) []string {
	outer := objc.Msg(s.Split, "splitView")
	found := 0

	var errs []string

	for _, it := range objc.ArrayItems(objc.Msg(objc.Msg(s.Window, "toolbar"), "items")) {
		if !objc.RespondsTo(it, "dividerIndex") {
			continue
		}

		found++
		id := objc.GoString(objc.Msg(it, "itemIdentifier"))
		want := int64(0)

		if strings.Contains(id, "Inspector") {
			want = 1
		}

		if sv, i := objc.Msg(it, "splitView"), objc.Send[int64](it, "dividerIndex"); sv != outer || i != want {
			errs = append(errs, fmt.Sprintf("%s: split %v (outer %v) divider %d want %d", id, sv, outer, i, want))
		}
	}

	if found != 2 {
		errs = append(errs, fmt.Sprintf("%d tracking separators, want 2", found))
	}

	return errs
}

// toggleSidePanes collapses and reopens the sidebar and the inspector the
// way the View menu and the toolbar buttons do: an action sent along the
// responder chain, from the editor to collapse and from the status bar
// (outside the split views) to reopen.
func toggleSidePanes(s *ui.Shell) (toggled, restored bool, detail string) {
	var (
		items []objc.ID
		width [2]float64
		notes []string
	)

	onMain(func() {
		items = objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))
		objc.Msg(s.Window, "makeFirstResponder:", s.Editor.Web.View)

		for i, it := range []objc.ID{items[0], items[2]} {
			width[i] = appkit.ViewBounds(objc.Msg(objc.Msg(it, "viewController"), "view")).Size.Width
		}
	})

	collapsed := func(it objc.ID) bool { return objc.Send[bool](it, "isCollapsed") }
	toggled, restored = true, true

	for i, step := range []struct {
		action string
		item   objc.ID
	}{{"toggleSidebar:", items[0]}, {"toggleInspector:", items[2]}} {
		var sent [2]bool

		send := func(from objc.ID, n int) func() {
			return func() { sent[n] = objc.Send[bool](from, "tryToPerform:with:", objc.Sel(step.action), objc.Nil) }
		}

		paneW := func() float64 {
			return appkit.ViewBounds(objc.Msg(objc.Msg(step.item, "viewController"), "view")).Size.Width
		}
		isOpen := func() bool { return !collapsed(step.item) && math.Abs(paneW()-width[i]) <= 1 }

		// isCollapsed turns true when the collapse animation starts. A
		// reopen sent before it ends can be undone by it (seen on macOS
		// 26), so the pane must be fully shut first: hidden or narrowed
		// to nothing. Reopened, it must stay open.
		onMain(send(s.Editor.Web.View, 0))
		shut := waitMain(loadTimeout, func() bool {
			v := objc.Msg(objc.Msg(step.item, "viewController"), "view")

			return collapsed(step.item) && (objc.Send[bool](v, "isHiddenOrHasHiddenAncestor") || paneW() <= 1)
		})
		onMain(send(s.Bar.MessageView(), 1))
		open := waitMain(loadTimeout, isOpen) && stillOpen(isOpen)

		toggled = toggled && sent[0] && shut
		restored = restored && sent[1] && open
		notes = append(notes, fmt.Sprintf("%s handled %v: collapsed %v, reopened at %.0f pt %v", step.action, sent, shut, width[i], open))
	}

	onMain(func() { layoutWindow(s.Window) })

	return toggled, restored, strings.Join(notes, "; ")
}

func statusBarChecks(rep *Report, r statusBarResult) {
	rep.check("statusbar-message", r.Message.Text == "Nothing to run." && r.Message.Level == app.StatusInfo &&
		r.IconHidden && r.After == r.RunStatus && r.AXValue == r.Message.Text,
		"bar %+v icon hidden %v, run status %q → %q, AX value %q", r.Message, r.IconHidden, r.RunStatus, r.After, r.AXValue)
	rep.check("statusbar-error-banner", r.ErrBanner && strings.HasPrefix(r.ErrDetail, "Not a project ID") &&
		r.ErrBar.Level == app.StatusError && strings.HasPrefix(r.ErrBar.Text, "Not a project ID") && r.ErrIcon && r.ErrCleared,
		"banner %v %q, bar %+v icon %v, hidden by the next message %v", r.ErrBanner, r.ErrDetail, r.ErrBar, r.ErrIcon, r.ErrCleared)
	rep.check("statusbar-layout", len(r.LayoutErrs) == 0, "%s", strings.Join(r.LayoutErrs, "; "))
	rep.check("toolbar-tracking-separators", len(r.Tracking) == 0, "%s", strings.Join(r.Tracking, "; "))
	rep.check("toggle-side-panes", r.Toggled && r.Restored, "%s", r.ToggleDetail)

	b := r.Billing
	rep.check("statusbar-billing", b.Title == app.FakeProject+" · Auto" && b.TitleEU == app.FakeProject+" · EU" &&
		b.TitleBack == b.Title && slices.Equal(b.Projects, b.Choices) && slices.Equal(b.Checked, []string{app.FakeProject}),
		"title %q, with EU %q, back %q; projects %q (choices %q), checked %q",
		b.Title, b.TitleEU, b.TitleBack, b.Projects, b.Choices, b.Checked)
	rep.check("statusbar-billing-pick", b.Picked == smokeBarProject &&
		strings.HasPrefix(b.Shown, smokeBarProject+" · ") && b.Back == app.FakeProject,
		"picked %q, title %q; back to %q", b.Picked, b.Shown, b.Back)
	rep.check("statusbar-billing-warning", b.Warn.Title == "No billing project" && b.Warn.Image && !b.Warn.Template &&
		strings.HasPrefix(b.Warn.ToolTip, "No billing project:") &&
		b.Set.Title == b.Title && !b.Set.Image && strings.HasPrefix(b.Set.ToolTip, "Billing project and location"),
		"without a project %+v; with %+v", b.Warn, b.Set)

	u := r.Usage
	rep.check("statusbar-usage", strings.HasPrefix(u.Label, "Today ") && u.Days == app.UsageChartDays && u.Jobs > 0 && u.SlotMs > 0 && u.Opened && u.Closed,
		"label %q, days %d, jobs %d, slotMs %d, popover open %v close %v", u.Label, u.Days, u.Jobs, u.SlotMs, u.Opened, u.Closed)

	h := r.Health
	wantSvcs := []string{"BigQuery", "bqpls", "Compose", "Autocomplete", "Catalog"}
	rep.check("statusbar-health", slices.Equal(h.Services, wantSvcs) && h.Opened && h.Closed,
		"services %q, popover open %v close %v", h.Services, h.Opened, h.Closed)

	named := h.ToolTip != ""
	for _, svc := range wantSvcs {
		named = named && strings.Contains(h.ToolTip, svc+": ")
	}

	rep.check("statusbar-health-label", named && h.Title == h.WantTitle,
		"indicator text %q (want %q), tooltip %q", h.Title, h.WantTitle, h.ToolTip)

	cw := r.CostWarn
	rep.check("statusbar-cost-warn", !cw.PendingWarn && cw.JumpWarn && strings.Contains(cw.JumpText, "→") && strings.Contains(cw.JumpText, "⚠") &&
		cw.PartWarn && strings.Contains(cw.PartText, "Partition filter required ⚠") && cw.ClearedWarn,
		"offline bound warned %v, jump %v %q, partition %v %q, cleared %v", cw.PendingWarn, cw.JumpWarn, cw.JumpText, cw.PartWarn, cw.PartText, cw.ClearedWarn)
	rep.check("status-cost-empty-hidden", !cw.EmptyShown && !slices.Contains(cw.EmptyTexts, "—") && cw.ShownAfter && cw.AXShown,
		"without an estimate shown %v, segment texts %q; with one shown %v, in the accessibility tree %v", cw.EmptyShown, cw.EmptyTexts, cw.ShownAfter, cw.AXShown)
}

// stillOpen reports whether isOpen keeps holding for half a second, after
// any animation of the pane has had time to end.
func stillOpen(isOpen func() bool) bool {
	for range 10 {
		time.Sleep(50 * time.Millisecond)

		var ok bool

		onMain(func() { ok = isOpen() })

		if !ok {
			return false
		}
	}

	return true
}
