//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// Summary view geometry and fonts, in points.
const (
	summaryGap          = 24.0 // below the status line
	summarySpacing      = 10.0 // between the sentence and the buttons
	summaryInset        = 16.0 // from the pane's sides
	summaryLineSize     = 13.0
	summaryObjectSize   = 12.0
	lineBreakTruncMid   = uint64(5) // NSLineBreakByTruncatingMiddle
	stackAlignCenterX   = int64(9)  // NSLayoutAttributeCenterX
	stackVertical       = int64(1)  // NSUserInterfaceLayoutOrientationVertical
	summaryPreviewTitle = "Preview"
	summaryRevealTitle  = "Show in Explorer"
	// summaryLoadTitle reads a CTAS's created table into the grid.
	summaryLoadTitle = "Load Rows"
)

// summaryView shows a statement's summary in the Results pane, where the
// grid would be: a sentence, the object's name, and Load Rows (a CTAS's
// created table), Preview and Show in Explorer buttons. It uses system colours and standard buttons only, so
// theme changes need nothing here.
//
// The view lives as long as its pane: it is built once, never per run.
// The buttons read target at click time and capture no run; target is a
// copy of the shown snapshot's (plain strings), dropped by set(nil, …).
type summaryView struct {
	View            objc.ID
	line, object    objc.ID // labels
	note            objc.ID // why a CTAS's created table shows no rows (nil in compact)
	noteScroll      objc.ID // scroll wrapper keeping long notes inside the pane
	noteBottom      objc.ID // active while noteScroll is shown (+1 retained)
	load            objc.ID // Load Rows (nil in the compact line)
	preview, reveal objc.ID // buttons
	buttons         objc.ID // their row
	target          *app.StatementTarget
}

// newSummaryView builds the hidden view; onPreview and onReveal receive
// the shown target when a button is clicked, onLoad (nil: no Load Rows)
// a click of Load Rows. compact lays it out as one line (the summary
// above a CTAS's rows); otherwise it stands centred where the grid would
// be.
func newSummaryView(onPreview, onReveal func(app.StatementTarget), onLoad func(), compact bool) *summaryView {
	v := &summaryView{}

	v.line = appkit.Label("", summaryLineSize)
	objc.Msg(v.line, "setTextColor:", appkit.SystemColor("labelColor"))

	v.object = appkit.Label("", summaryObjectSize)
	objc.Msg(v.object, "setFont:", appkit.SystemFont(appkit.UISize(summaryObjectSize), appkit.WeightRegular, true))
	objc.Msg(v.object, "setSelectable:", true)
	objc.Msg(v.object, "setLineBreakMode:", lineBreakTruncMid)
	appkit.SetCompressionResistance(v.object, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	click := func(fn func(app.StatementTarget)) func() {
		return func() {
			if t := v.target; t != nil {
				fn(*t)
			}
		}
	}

	v.preview = appkit.Button(summaryPreviewTitle, click(onPreview))
	v.reveal = appkit.Button(summaryRevealTitle, click(onReveal))
	buttons := []objc.ID{v.preview, v.reveal}

	if onLoad != nil {
		v.load = appkit.Button(summaryLoadTitle, onLoad)
		appkit.SetToolTip(v.load, "Read the created table's rows into the grid")
		buttons = append([]objc.ID{v.load}, buttons...)
	}

	// The row starts hidden, and hides with the view (set): pinned in the
	// pane even while hidden, the view would otherwise keep the width of
	// every button as the pane's minimum.
	v.buttons = appkit.HStack(8, buttons...)
	appkit.SetHidden(v.buttons, true)

	if compact {
		objc.Msg(v.preview, "setControlSize:", controlSizeSmall)
		objc.Msg(v.reveal, "setControlSize:", controlSizeSmall)
		v.View = appkit.HStack(6, v.line, v.object, v.buttons)
	} else {
		v.note, v.noteScroll = newSummaryNote()
		v.View = objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(appkit.HStack(6, v.line, v.object), v.buttons))
		objc.Msg(v.View, "setOrientation:", stackVertical)
		objc.Msg(v.View, "setAlignment:", stackAlignCenterX)
		objc.Msg(v.View, "setSpacing:", summarySpacing)
	}

	objc.Msg(v.View, "setDetachesHiddenViews:", true)
	appkit.UseAutoLayout(v.View)
	appkit.SetHidden(v.View, true)

	return v
}

const scrollerStyleOverlay = int64(1)

var summaryNoteScrollClass = objc.LazyClass("BQUISummaryNoteScroll", "NSScrollView", nil, func() []objc.Method {
	return []objc.Method{
		{Sel: "setScrollerStyle:", Fn: func(self objc.ID, cmd objc.SEL, _ int64) {
			objc.SendSuperOf[objc.ID](self, objc.Cls("NSScrollView"), cmd, scrollerStyleOverlay)
		}},
	}
})

var summaryNoteDocClass = objc.LazyClass("BQUISummaryNoteDoc", "NSView", nil, func() []objc.Method {
	return []objc.Method{
		{Sel: "isFlipped", Fn: func(objc.ID, objc.SEL) bool { return true }},
	}
})

// newSummaryNote builds a wrapping, selectable secondary label in an overlay
// scroll view that uses its natural height for short notes and scrolls inside
// the pane when a read error exceeds the available space.
func newSummaryNote() (note, scroll objc.ID) {
	note = appkit.WrappingLabel("", 0)
	objc.Msg(note, "setSelectable:", true)
	objc.Msg(note, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	objc.Msg(note, "setAlignment:", appkit.TextAlignmentCenter)
	appkit.UseAutoLayout(note)

	doc := objc.Msg(objc.Msg(objc.Msg(summaryNoteDocClass(), "alloc"), "init"), "autorelease")
	appkit.UseAutoLayout(doc)
	objc.Msg(doc, "addSubview:", note)

	scroll = objc.Msg(objc.Msg(objc.Msg(summaryNoteScrollClass(), "alloc"), "init"), "autorelease")
	appkit.UseAutoLayout(scroll)
	objc.Msg(scroll, "setBorderType:", uint64(0))
	objc.Msg(scroll, "setDrawsBackground:", false)
	objc.Msg(scroll, "setHasVerticalScroller:", true)
	objc.Msg(scroll, "setAutohidesScrollers:", true)
	objc.Msg(scroll, "setScrollerStyle:", scrollerStyleOverlay)
	objc.Msg(scroll, "setDocumentView:", doc)

	clip := objc.Msg(scroll, "contentView")

	const noteSidePad = 2.0 // borderless NSTextField horizontal alignment-rect inset

	fit := appkit.Equal(appkit.Anchor(scroll, "heightAnchor"), appkit.Anchor(doc, "heightAnchor"), 0)
	// Give the note its full height without imposing it on the pane or window.
	objc.Msg(fit, "setPriority:", appkit.HScrollFitPrio)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(note, "leadingAnchor"), appkit.Anchor(doc, "leadingAnchor"), noteSidePad),
		appkit.Equal(appkit.Anchor(note, "trailingAnchor"), appkit.Anchor(doc, "trailingAnchor"), -noteSidePad),
		appkit.Equal(appkit.Anchor(note, "topAnchor"), appkit.Anchor(doc, "topAnchor"), 0),
		appkit.Equal(appkit.Anchor(doc, "bottomAnchor"), appkit.Anchor(note, "bottomAnchor"), 0),
		appkit.Equal(appkit.Anchor(doc, "leadingAnchor"), appkit.Anchor(clip, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(doc, "topAnchor"), appkit.Anchor(clip, "topAnchor"), 0),
		appkit.Equal(appkit.Anchor(doc, "widthAnchor"), appkit.Anchor(clip, "widthAnchor"), 0),
		fit,
	)
	appkit.SetHidden(scroll, true)

	return note, scroll
}

// place adds the view (and its note scroll view) to pane, centred below
// above (the status stack).
func (v *summaryView) place(pane, above objc.ID) {
	objc.Msg(pane, "addSubview:", v.View)
	cs := []objc.ID{
		appkit.Equal(appkit.Anchor(v.View, "topAnchor"), appkit.Anchor(above, "bottomAnchor"), summaryGap),
		appkit.Equal(appkit.Anchor(v.View, "centerXAnchor"), appkit.Anchor(pane, "centerXAnchor"), 0),
		appkit.GreaterOrEqual(appkit.Anchor(v.View, "leadingAnchor"), appkit.Anchor(pane, "leadingAnchor"), summaryInset),
		appkit.LessOrEqual(appkit.Anchor(v.View, "trailingAnchor"), appkit.Anchor(pane, "trailingAnchor"), -summaryInset),
	}

	if v.noteScroll != objc.Nil {
		objc.Msg(pane, "addSubview:", v.noteScroll)
		cs = append(cs,
			appkit.Equal(appkit.Anchor(v.noteScroll, "topAnchor"), appkit.Anchor(v.View, "bottomAnchor"), summarySpacing),
			appkit.Equal(appkit.Anchor(v.noteScroll, "leadingAnchor"), appkit.Anchor(pane, "leadingAnchor"), summaryInset),
			appkit.Equal(appkit.Anchor(v.noteScroll, "trailingAnchor"), appkit.Anchor(pane, "trailingAnchor"), -summaryInset),
		)

		// Below editorResultsHolding (250) so a tall note scrolls inside the
		// pane instead of moving split dividers or resizing the window, and
		// active only while the note is shown.
		bottom := objc.Retain(appkit.LessOrEqual(appkit.Anchor(v.noteScroll, "bottomAnchor"), appkit.Anchor(pane, "bottomAnchor"), -summaryInset))
		objc.Msg(bottom, "setPriority:", appkit.PriorityDefaultLow-1)
		v.noteBottom = bottom
		objc.Tie(pane, func() { objc.Release(bottom) })
	}

	appkit.Activate(cs...)
}

// set shows sum (nil hides the view and forgets the target); canPreview
// and canReveal say whether the host wired those actions, canLoad that
// Load Rows applies (a CTAS whose rows are not shown yet).
func (v *summaryView) set(sum *app.StatementSummary, canPreview, canReveal, canLoad bool) {
	v.target = nil

	if sum == nil {
		appkit.SetHidden(v.View, true)
		appkit.SetHidden(v.buttons, true)
		v.setNote("")

		return
	}

	// Unchanged text is left alone: setting it again would end the
	// selection, and the focus, View Results gave the object's name.
	setIfChanged(v.line, sum.Line)
	setIfChanged(v.object, sum.Object)
	appkit.SetToolTip(v.object, sum.Object)
	appkit.SetHidden(v.object, sum.Object == "")

	preview, reveal := false, false

	if sum.Target != nil {
		t := *sum.Target
		v.target = &t
		preview, reveal = canPreview && t.Preview, canReveal && t.Reveal
	}

	load := canLoad && v.load != objc.Nil
	if v.load != objc.Nil {
		appkit.SetHidden(v.load, !load)
	}

	appkit.SetHidden(v.preview, !preview)
	appkit.SetHidden(v.reveal, !reveal)
	appkit.SetHidden(v.buttons, !preview && !reveal && !load)
	v.setNote(sum.RowsNote)
	appkit.SetHidden(v.View, false)
}

func (v *summaryView) setNote(text string) {
	if v.note == objc.Nil {
		return
	}

	if appkit.StringValue(v.note) != text {
		appkit.SetString(v.note, text)
		clip := objc.Msg(v.noteScroll, "contentView")
		objc.Msg(clip, "scrollToPoint:", appkit.Point{})
		objc.Msg(v.noteScroll, "reflectScrolledClipView:", clip)
	}

	show := text != ""
	appkit.SetHidden(v.noteScroll, !show)

	if v.noteBottom != objc.Nil {
		objc.Msg(v.noteBottom, "setActive:", show)
	}
}

// syncSummary shows the shown run's statement summary while it applies
// (a finished run and no app error over it): where the grid would be, or
// as one line above the rows of the table a CTAS created.
func (p *ResultsPane) syncSummary() {
	var sum, line *app.StatementSummary
	if p.run != nil && !p.problem && p.snap.State == app.RunDone {
		if p.grid == nil {
			sum = p.snap.Summary
		} else {
			line = p.snap.Summary
		}
	}

	canLoad := sum != nil && p.LoadRows != nil && app.CanLoadRows(p.snap)
	p.summary.set(sum, p.PreviewObject != nil, p.ShowInExplorer != nil, canLoad)
	p.summaryLine.set(line, p.PreviewObject != nil, p.ShowInExplorer != nil, false)
}

// SummaryProbe is what the summary view shows (smoke checks).
type SummaryProbe struct {
	Visible         bool
	Line, Object    string
	Note            string // why a CTAS's rows are not shown
	Preview, Reveal bool   // the buttons are shown
	Load            bool   // Load Rows is shown
}

// Summary reports the summary view (smoke checks).
func (p *ResultsPane) Summary() SummaryProbe { return p.summary.probe() }

// SummaryLine reports the one-line summary above a CTAS's rows (smoke
// checks).
func (p *ResultsPane) SummaryLine() SummaryProbe { return p.summaryLine.probe() }

func (v *summaryView) probe() SummaryProbe {
	var note string
	if !viewHidden(v.View) && v.note != objc.Nil && !viewHidden(v.noteScroll) {
		note = appkit.StringValue(v.note)
	}

	return SummaryProbe{
		Visible: !viewHidden(v.View),
		Line:    appkit.StringValue(v.line),
		Object:  appkit.StringValue(v.object),
		Note:    note,
		Preview: !viewHidden(v.View) && !viewHidden(v.preview),
		Reveal:  !viewHidden(v.View) && !viewHidden(v.reveal),
		Load:    !viewHidden(v.View) && v.load != objc.Nil && !viewHidden(v.load),
	}
}

// ClickSummary clicks the summary button titled title ("Load Rows",
// "Preview" or "Show in Explorer"), in the summary shown (where the grid would be, or
// the line above a CTAS's rows); false when it is hidden (smoke checks).
func (p *ResultsPane) ClickSummary(title string) bool {
	v := p.summary
	if viewHidden(v.View) {
		v = p.summaryLine
	}

	b := map[string]objc.ID{summaryPreviewTitle: v.preview, summaryRevealTitle: v.reveal, summaryLoadTitle: v.load}[title]
	if b == objc.Nil || viewHidden(v.View) || viewHidden(b) {
		return false
	}

	objc.Msg(b, "performClick:", objc.Nil)

	return true
}

// Value returns the value of the first loaded Job info row keyed key
// (smoke checks).
func (p *JobPane) Value(key string) (string, bool) {
	item := p.src.itemOf(key)
	if item == 0 {
		return "", false
	}

	return p.src.rows[item].Value, true
}

func viewHidden(v objc.ID) bool { return objc.Send[bool](v, "isHidden") }

// setIfChanged sets a label's text unless it already shows it.
func setIfChanged(label objc.ID, text string) {
	if appkit.StringValue(label) != text {
		appkit.SetString(label, text)
	}
}
