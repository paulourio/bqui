//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

const (
	searchHelpWidth    = 420.0
	searchHelpInset    = 12.0
	searchHelpFontSize = 12.0
)

// searchHelp is a "?" button beside a search field that shows the field's
// search syntax in a popover. The text comes from the field's grammar
// (search.Help through app.JobSearchHelp, picker.Help or sidebar.Help),
// never written per field. Main thread only.
type searchHelp struct {
	Button objc.ID
	text   string
	pop    *appkit.Popover
	still  bool // no popover animation (deterministic runs)
}

// newSearchHelp makes the "?" button for a field whose syntax is text: a
// borderless questionmark.circle symbol at the small symbol scale, lighter than
// the sidebar's star beside it and the larger bordered help bezel. The caller places Button (it uses auto
// layout) and calls release when the field's window closes.
func newSearchHelp(text string, deterministic bool) *searchHelp {
	h := &searchHelp{text: text, still: deterministic}

	btn := objc.Msg(objc.Msg(objc.Cls("NSButton"), "alloc"), "initWithFrame:", appkit.MakeRect(0, 0, 0, 0))
	objc.Msg(btn, "autorelease")
	objc.Msg(btn, "setBordered:", false)
	objc.Msg(btn, "setTitle:", objc.String(""))
	objc.Msg(btn, "setImage:", appkit.SymbolImage("questionmark.circle", "Search syntax"))
	objc.Msg(btn, "setContentTintColor:", appkit.SystemColor("secondaryLabelColor"))
	objc.Msg(btn, "setToolTip:", objc.String("Search syntax"))
	appkit.SetAccessibilityLabel(btn, "Search syntax")
	objc.Msg(btn, "setTarget:", objc.TargetFor(btn, func(objc.ID) { h.toggle() }))
	objc.Msg(btn, "setAction:", objc.Sel(objc.ActionSelector))
	appkit.UseAutoLayout(btn)
	appkit.SetHuggingPriority(btn, appkit.OrientHorizontal, appkit.PriorityDefaultHigh)
	appkit.SetCompressionResistance(btn, appkit.OrientHorizontal, appkit.PriorityDefaultHigh)
	h.Button = btn

	return h
}

// Text returns the help the popover shows (smoke checks).
func (h *searchHelp) Text() string { return h.text }

// Shown reports whether the popover is open (smoke checks).
func (h *searchHelp) Shown() bool { return h != nil && h.pop.Shown() }

// toggle opens the popover under the button, or closes it.
func (h *searchHelp) toggle() {
	if h.pop == nil {
		label := appkit.WrappingLabel(h.text, searchHelpFontSize)
		objc.Msg(label, "setSelectable:", true)

		width := appkit.UISize(searchHelpWidth)
		root := appkit.NewView()
		appkit.AddFilling(root, label, searchHelpInset)
		appkit.Activate(appkit.EqualConst(appkit.Anchor(root, "widthAnchor"), width))
		objc.Msg(label, "setPreferredMaxLayoutWidth:", width-2*searchHelpInset)
		objc.Msg(root, "layoutSubtreeIfNeeded")

		height := objc.Send[appkit.Size](root, "fittingSize").Height
		h.pop = appkit.NewPopover(root, width, height, nil)
		if h.still {
			h.pop.SetAnimates(false)
		}
	}

	h.pop.Toggle(h.Button, appkit.EdgeMinY)
}

// release closes the popover and lets it go.
func (h *searchHelp) release() {
	if h != nil && h.pop != nil {
		h.pop.Release()
		h.pop = nil
	}
}
