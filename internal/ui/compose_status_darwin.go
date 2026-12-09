package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/objc"
)

const composeTip = "Compose agent and model. Choose another model or agent, or when ghost text asks the AI, here."

// composeSegment is the status bar's Compose pull-down: the agent and
// model in use, with a menu to change them (compose.Service.StatusMenu).
type composeSegment struct {
	popup objc.ID
	// sub is the target of every submenu entry (a model's effort
	// levels); the pop-up's own action only hears its top-level entries.
	sub   objc.ID
	items []compose.MenuItem // the menu's entries and submenu entries, by tag-1
}

// newComposeSegment builds the pull-down, whose Ghost Text submenu also
// sets when AI ghost text runs, and puts it right before the
// billing project pull-down.
func (s *Shell) newComposeSegment() {
	// The status bar keeps the pull-down; the window's close frees it.
	p := objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSPopUpButton"), "alloc"),
		"initWithFrame:pullsDown:", appkit.MakeRect(0, 0, 0, 0), true), "autorelease") // see appkit.NewView
	objc.Msg(p, "setBordered:", false)
	objc.Msg(p, "setControlSize:", controlSizeSmall)
	objc.Msg(p, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", appkit.UISize(statusFontSize)))
	objc.Msg(p, "setAutoenablesItems:", false)
	objc.Msg(p, "setToolTip:", objc.String(composeTip))
	appkit.SetAccessibilityLabel(p, "Compose agent and model")
	// The pull-down owns both targets, so they go with the window.
	objc.Msg(p, "setTarget:", objc.TargetFor(p, func(objc.ID) { s.onComposeMenu() }))
	objc.Msg(p, "setAction:", objc.Sel(objc.ActionSelector))

	sub := objc.TargetFor(p, func(item objc.ID) { s.runComposeItem(int(objc.Send[int64](item, "tag"))) })
	s.composeBar = &composeSegment{popup: p, sub: sub}
	s.Bar.insertNextTo(p, s.Bar.billing, false)
	s.refreshComposeSegment()
}

// refreshComposeSegment rebuilds the pull-down from what Compose knows
// now; it reads only cached state.
func (s *Shell) refreshComposeSegment() {
	if s.closed || s.composeBar == nil || s.compose == nil {
		return
	}

	m := s.compose.StatusMenu().WithGhost(compose.GhostMenu(s.ghost.mode, s.ghost.source, s.ghost.problem()))
	title, items := m.Title, m.Items
	p := s.composeBar.popup

	objc.Msg(p, "removeAllItems")
	menu := objc.Msg(p, "menu")

	// A pull-down shows its first item as its title.
	objc.Msg(menu, "addItemWithTitle:action:keyEquivalent:", objc.String(title), objc.SEL(0), objc.String(""))

	// flat numbers every entry, submenus' included, by tag-1.
	var flat []compose.MenuItem

	add := func(menu objc.ID, it compose.MenuItem, target objc.ID) objc.ID {
		flat = append(flat, it)

		action := objc.SEL(0) // the pop-up's action runs it
		if target != objc.Nil {
			action = objc.Sel(objc.ActionSelector)
		}

		mi := objc.Msg(menu, "addItemWithTitle:action:keyEquivalent:", objc.String(it.Title), action, objc.String(""))
		objc.Msg(mi, "setEnabled:", it.Enabled)
		objc.Msg(mi, "setTag:", int64(len(flat)))

		if target != objc.Nil {
			objc.Msg(mi, "setTarget:", target)
		}

		if it.Checked {
			objc.Msg(mi, "setState:", int64(1)) // NSControlStateValueOn
		}

		return mi
	}

	for _, it := range items {
		if it.Separator {
			objc.Msg(menu, "addItem:", objc.Msg(objc.Cls("NSMenuItem"), "separatorItem"))

			continue
		}

		mi := add(menu, it, objc.Nil)
		if len(it.Items) == 0 {
			continue
		}

		sub := objc.Msg(objc.Msg(objc.Cls("NSMenu"), "alloc"), "initWithTitle:", objc.String(it.Title))
		objc.Msg(sub, "setAutoenablesItems:", false)

		for _, si := range it.Items {
			if si.Separator {
				objc.Msg(sub, "addItem:", objc.Msg(objc.Cls("NSMenuItem"), "separatorItem"))

				continue
			}

			add(sub, si, s.composeBar.sub)
		}

		objc.Msg(mi, "setSubmenu:", sub)
		objc.Release(sub) // the item keeps it
	}

	s.composeBar.items = flat

	// While the agent cannot start, the tooltip says why; otherwise it
	// explains the segment.
	tip := composeTip
	if m.Blocked != "" {
		tip = "Compose cannot start: " + m.Blocked
	}

	objc.Msg(p, "setToolTip:", objc.String(tip))
	s.refreshAllHealth()
}

// onComposeMenu runs the chosen top-level entry.
func (s *Shell) onComposeMenu() {
	s.runComposeItem(int(objc.Send[int64](objc.Msg(s.composeBar.popup, "selectedItem"), "tag")))
}

// runComposeItem runs the entry tagged tag.
func (s *Shell) runComposeItem(tag int) {
	if tag < 1 || tag > len(s.composeBar.items) {
		return
	}

	it := s.composeBar.items[tag-1]

	switch it.Action {
	case compose.MenuModel:
		s.SetComposeModel(it.Agent, compose.Pick{Model: it.Value, Effort: it.Effort})
	case compose.MenuAgent:
		s.SetComposeAgent(it.Value)
	case compose.MenuStop:
		s.StopComposeAgents()
	case compose.MenuSettings:
		s.ShowPreferences()
	case compose.MenuGhostMode:
		s.setGhostKey("ai", it.Value)
	case compose.MenuGhostSource:
		s.setGhostKey("ai_source", it.Value)
	case compose.MenuNone:
	}
}

// SetComposeModel sets the model and level of one agent profile in the
// user file ([ui.compose.agents.<agent>] model and effort); the next box
// uses them.
func (s *Shell) SetComposeModel(agent string, p compose.Pick) {
	if s.saveComposeModel(agent, p) {
		name := p.Model
		if p.Effort != "" {
			name += " (" + p.Effort + ")"
		}

		s.status("Compose uses " + name + " from the next box.")
	}
}

// onComposeModel saves the model the user picked inside a Compose box, so
// the status bar and the next box agree with it; the box already shows
// the switch. It runs off the main thread.
func (s *Shell) onComposeModel(agent string, p compose.Pick) {
	s.main(func() { s.saveComposeModel(agent, p) })
}

// saveComposeModel writes [ui.compose.agents.<agent>] model and effort
// for pick p: Antigravity's claude-opus-5-5-high is model =
// "claude-opus-5-5" and effort = "high", Kiro's claude-haiku-5.5 at
// high is model = "claude-haiku-5.5" and effort = "high", and a model
// without levels has effort = "". It applies the user file; a model
// change keeps the running agents (compose.Service.Configure). It reports
// success. A user file the user turned off is a warning; a failed write
// is an error.
func (s *Shell) saveComposeModel(agent string, p compose.Pick) bool {
	path := s.opts.Config.UserConfigPath()
	if path == "" {
		s.warn("Compose model: " + userFileDisabledText)

		return false
	}

	model, effort := p.Model, p.Effort
	if s.compose != nil {
		model, effort = s.compose.SettingModel(agent, p)
	}

	keys := []app.UserKey{{Name: "model", Value: model}, {Name: "effort", Value: effort}}

	if err := app.SetUserKeys(path, "ui.compose.agents."+agent, keys); err != nil {
		s.fail("Could not save the Compose model", err)

		return false
	}

	_ = s.opts.Config.Invalidate()
	s.ApplyUserSettings()

	return true
}

// ChooseComposeLevel chooses level in the submenu of model in the
// pull-down's menu, as a click would, and reports whether both were
// there (smoke checks).
func (s *Shell) ChooseComposeLevel(model, level string) bool {
	if s.composeBar == nil {
		return false
	}

	mi := objc.Msg(objc.Msg(s.composeBar.popup, "menu"), "itemWithTitle:", objc.String(model))
	if mi == objc.Nil {
		return false
	}

	sub := objc.Msg(mi, "submenu")
	if sub == objc.Nil {
		return false
	}

	i := objc.Send[int64](sub, "indexOfItemWithTitle:", objc.String(level))
	if i < 0 {
		return false
	}

	objc.Msg(sub, "performActionForItemAtIndex:", i)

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
