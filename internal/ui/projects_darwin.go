//go:build darwin

package ui

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// maxProjectMenu caps the Add Project submenu (the rest via Other…).
const maxProjectMenu = 50

// addProjectMenu offers the user's projects that are not in the explorer,
// and Other… to type any project ID (e.g. public datasets).
func (s *Shell) addProjectMenu() appkit.MenuItem {
	var items []appkit.MenuItem

	for _, p := range s.all {
		if slices.Contains(s.settings.PinnedProjects, p) {
			continue
		}

		if len(items) == maxProjectMenu {
			items = append(items, appkit.MenuItem{Title: "More projects: use Other…"})

			break
		}

		items = append(items, appkit.MenuItem{Title: p, Run: func() { s.AddProject(p) }})
	}

	if len(items) > 0 {
		items = append(items, appkit.MenuItem{})
	}

	items = append(items, appkit.MenuItem{Title: "Other…", Symbol: "ellipsis.circle", Run: s.promptAddProject})

	return appkit.MenuItem{Title: "Add Project", Symbol: "plus.circle", Submenu: &appkit.Menu{Title: "Add Project", Items: items}}
}

func (s *Shell) promptAddProject() {
	id, ok := appkit.Prompt("Add Project", "Enter a project ID to show in the explorer (for example bigquery-public-data).", "")
	if ok {
		s.AddProject(id)
	}
}

// AddProject pins a project in the explorer (saved) and reveals it.
func (s *Shell) AddProject(project string) {
	project = strings.TrimSpace(strings.ReplaceAll(project, "`", ""))
	if project == "" || strings.ContainsAny(project, " \t/") {
		s.failText("Not a project ID: “" + project + "”.")

		return
	}

	if s.settings.Pin(project) {
		if s.App != nil {
			for _, w := range s.windows {
				if !w.closed {
					w.showPinned()
					w.rebuildBillingMenu()
				}
			}
		} else {
			s.showPinned()
			s.rebuildBillingMenu()
		}

		s.saveSettings()
	}

	s.SelectSidebar(SidebarExplorer)

	if id, ok := s.Explorer.Model.Find(project, "", ""); ok {
		s.Explorer.Outline.Select(id)
	}

	s.status("Added " + project + " to the explorer.")
}

// projectMenuInput is what the billing project menu shows.
func (s *Shell) projectMenuInput() app.ProjectMenuInput {
	return app.ProjectMenuInput{
		Choices:  s.ProjectChoices(),
		Billing:  s.settings.BillingProject,
		Location: s.settings.Prefs.Location,
		Load:     s.projects.state,
	}
}

// fillProjectMenu replaces popup's items with a billing project menu;
// each item's tag is its app.ProjectPick.
func fillProjectMenu(popup objc.ID, items []app.ProjectMenuItem) {
	objc.Msg(popup, "removeAllItems")
	menu := objc.Msg(popup, "menu")

	for _, it := range items {
		if it.Separator {
			objc.Msg(menu, "addItem:", objc.Msg(objc.Cls("NSMenuItem"), "separatorItem"))

			continue
		}

		item := objc.Msg(menu, "addItemWithTitle:action:keyEquivalent:", objc.String(it.Title), objc.SEL(0), objc.String(""))
		objc.Msg(item, "setEnabled:", it.Enabled)
		objc.Msg(item, "setTag:", int64(it.Pick))

		if it.Checked {
			objc.Msg(item, "setState:", int64(1)) // NSControlStateValueOn
		}

		if it.ToolTip != "" {
			objc.Msg(item, "setToolTip:", objc.String(it.ToolTip))
		}

		if it.Warning {
			objc.Msg(item, "setImage:", appkit.ColorSymbolImage("exclamationmark.triangle.fill", "Warning",
				appkit.SystemColor("systemOrangeColor"), appkit.UISize(statusFontSize)))
		}
	}
}
