package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/objc"
)

// composeSegment is the status bar's Compose pull-down: the agent and
// model in use, with a menu to change them (compose.Service.StatusMenu).
type composeSegment struct {
	popup objc.ID
	items []compose.MenuItem // the menu's entries, by tag-1
}

// newComposeSegment builds the pull-down and puts it right before the
// billing project pull-down.
func (s *Shell) newComposeSegment() {
	p := objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSPopUpButton"), "alloc"), "initWithFrame:pullsDown:", appkit.MakeRect(0, 0, 0, 0), true), "autorelease")
	objc.Msg(p, "setBordered:", false)
	objc.Msg(p, "setControlSize:", controlSizeSmall)
	objc.Msg(p, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", appkit.UISize(statusFontSize)))
	objc.Msg(p, "setAutoenablesItems:", false)
	objc.Msg(p, "setToolTip:", objc.String("Compose agent and model. Choose another model or agent here."))
	appkit.SetAccessibilityLabel(p, "Compose agent and model")
	objc.Msg(p, "setTarget:", objc.TargetFor(p, func(objc.ID) { s.onComposeMenu() }))
	objc.Msg(p, "setAction:", objc.Sel(objc.ActionSelector))

	s.composeBar = &composeSegment{popup: p}
	s.Bar.insertNextTo(p, s.Bar.billing, false)
	s.refreshComposeSegment()
}

// refreshComposeSegment rebuilds the pull-down from what Compose knows
// now; it reads only cached state.
func (s *Shell) refreshComposeSegment() {
	if s.closed || s.composeBar == nil || s.compose == nil {
		return
	}

	m := s.compose.StatusMenu()
	title, items := m.Title, m.Items
	p := s.composeBar.popup

	objc.Msg(p, "removeAllItems")
	menu := objc.Msg(p, "menu")

	// A pull-down shows its first item as its title.
	objc.Msg(menu, "addItemWithTitle:action:keyEquivalent:", objc.String(title), objc.SEL(0), objc.String(""))

	for i, it := range items {
		if it.Separator {
			objc.Msg(menu, "addItem:", objc.Msg(objc.Cls("NSMenuItem"), "separatorItem"))

			continue
		}

		mi := objc.Msg(menu, "addItemWithTitle:action:keyEquivalent:", objc.String(it.Title), objc.SEL(0), objc.String(""))
		objc.Msg(mi, "setEnabled:", it.Enabled)
		objc.Msg(mi, "setTag:", int64(i+1))

		if it.Checked {
			objc.Msg(mi, "setState:", int64(1)) // NSControlStateValueOn
		}
	}

	s.composeBar.items = items

	// While the agent cannot start, the tooltip says why; otherwise it
	// explains the segment.
	tip := "Compose agent and model. Choose another model or agent here."
	if m.Blocked != "" {
		tip = "Compose cannot start: " + m.Blocked
	}

	objc.Msg(p, "setToolTip:", objc.String(tip))
	s.refreshAllHealth()
}

// onComposeMenu runs the chosen entry.
func (s *Shell) onComposeMenu() {
	tag := int(objc.Send[int64](objc.Msg(s.composeBar.popup, "selectedItem"), "tag"))
	if tag < 1 || tag > len(s.composeBar.items) {
		return
	}

	it := s.composeBar.items[tag-1]

	switch it.Action {
	case compose.MenuModel:
		s.SetComposeModel(it.Agent, it.Value)
	case compose.MenuAgent:
		s.SetComposeAgent(it.Value)
	case compose.MenuStop:
		s.StopComposeAgents()
	case compose.MenuSettings:
		s.ShowPreferences()
	case compose.MenuNone:
	}
}

// SetComposeModel sets the model of one agent profile in the user file
// ([ui.compose.agents.<agent>] model); the next box uses it.
func (s *Shell) SetComposeModel(agent, model string) {
	if s.saveComposeModel(agent, model) {
		s.status("Compose uses " + model + " from the next box.")
	}
}

// onComposeModel saves the model the user picked inside a Compose box, so
// the status bar and the next box agree with it; the box already shows
// the switch. It runs off the main thread.
func (s *Shell) onComposeModel(agent, model string) {
	s.main(func() { s.saveComposeModel(agent, model) })
}

// saveComposeModel writes [ui.compose.agents.<agent>] model and applies
// the user file; a model change keeps the running agents
// (compose.Service.Configure). It reports success. A user file the
// user turned off is a warning; a failed write is an error.
func (s *Shell) saveComposeModel(agent, model string) bool {
	path := s.opts.Config.UserConfigPath()
	if path == "" {
		s.warn("Compose model: " + userFileDisabledText)

		return false
	}

	if err := app.SetUserKeys(path, "ui.compose.agents."+agent, []app.UserKey{{Name: "model", Value: model}}); err != nil {
		s.fail("Could not save the Compose model", err)

		return false
	}

	_ = s.opts.Config.Invalidate()
	s.ApplyUserSettings()

	return true
}

// ComposeSegmentState reports the pull-down's title and entries (smoke
// checks).
func (s *Shell) ComposeSegmentState() (string, []compose.MenuItem) {
	if s.composeBar == nil {
		return "", nil
	}

	return objc.GoString(objc.Msg(s.composeBar.popup, "itemTitleAtIndex:", int64(0))), s.composeBar.items
}
