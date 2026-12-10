//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// tabPrefPrio is the priority of a preferred width inside a tab, such as
// a search field's 220 pt: below NSLayoutPriorityFittingSizeCompression
// (50), so the tab's fitting width, and with it the job tree's bound,
// counts what the tab needs rather than what it would like.
const tabPrefPrio = float32(48)

// tabHiddenWidthPrio holds a hidden tab at the parent's width: above the
// tab's own wishes (hugging, a preferred width), so it keeps the width it
// would have when shown, and below required, so a tab that needs more
// than the parent has stays wider instead of conflicting.
const tabHiddenWidthPrio = float32(999)

// tabDeck stacks tab views in one parent, one shown at a time. Only the
// shown view's trailing edge is tied to the parent's: a hidden view keeps
// the parent's width through a constant that follows the parent's
// frame, so its widths, such as a toolbar's controls, neither raise the
// parent's fitting width nor push the parent wider. The job tree beside
// the tabs clamps to that fitting width (JobList.clampWidth), so its
// bound follows the visible tab.
type tabDeck struct {
	parent objc.ID
	views  []objc.ID
	trail  []objc.ID // each view's trailing edge on the parent's, active while shown
	width  []objc.ID // each view's width at the parent's, active while hidden
	shown  int
}

// newTabDeck adds views to parent and shows the first.
func newTabDeck(parent objc.ID, views []objc.ID) *tabDeck {
	d := &tabDeck{parent: parent, views: views, trail: make([]objc.ID, len(views)), width: make([]objc.ID, len(views)), shown: -1}

	for i, v := range views {
		appkit.UseAutoLayout(v)
		objc.Msg(parent, "addSubview:", v)

		// Kept while inactive: the view owns them.
		d.trail[i] = objc.Own(v, objc.Retain(appkit.Equal(appkit.Anchor(v, "trailingAnchor"), appkit.Anchor(parent, "trailingAnchor"), 0)))
		d.width[i] = objc.Own(v, objc.Retain(appkit.EqualConst(appkit.Anchor(v, "widthAnchor"), 0)))
		objc.Msg(d.width[i], "setPriority:", tabHiddenWidthPrio)

		appkit.Activate(
			appkit.Equal(appkit.Anchor(v, "leadingAnchor"), appkit.Anchor(parent, "leadingAnchor"), 0),
			appkit.Equal(appkit.Anchor(v, "topAnchor"), appkit.Anchor(parent, "topAnchor"), 0),
			appkit.Equal(appkit.Anchor(v, "bottomAnchor"), appkit.Anchor(parent, "bottomAnchor"), 0),
		)
	}

	appkit.OnFrameChange(parent, d.follow)
	d.show(0)

	return d
}

// show shows view i and hides the others.
func (d *tabDeck) show(i int) {
	d.shown = i
	d.follow()

	for j, v := range d.views {
		if j != i {
			objc.Msg(d.trail[j], "setActive:", false) // first, so the two never bind at once
			objc.Msg(d.width[j], "setActive:", true)
			appkit.SetHidden(v, true)
		}
	}

	if i >= 0 && i < len(d.views) {
		objc.Msg(d.width[i], "setActive:", false)
		objc.Msg(d.trail[i], "setActive:", true)
		appkit.SetHidden(d.views[i], false)
	}
}

// follow gives the hidden views the parent's width.
func (d *tabDeck) follow() {
	w := appkit.ViewBounds(d.parent).Size.Width
	for j, c := range d.width {
		if j != d.shown && objc.Send[float64](c, "constant") != w {
			objc.Msg(c, "setConstant:", w)
		}
	}
}
