package app

import (
	"slices"
	"strconv"
)

// ProjectPick is what choosing a project menu item does (the item's tag).
type ProjectPick int64

// Project menu picks.
const (
	PickProject ProjectPick = iota // bill the item's project
	PickEnterID                    // type a project ID
	PickRefresh                    // list the projects again
	PickNone                       // a title or a note: nothing
)

// MaxProjectItems caps the projects a project menu lists; the billing
// project is always among them.
const MaxProjectItems = 200

// ProjectMenuItem is one row of a billing project menu.
type ProjectMenuItem struct {
	Title, ToolTip string
	Pick           ProjectPick
	Enabled        bool
	Checked        bool
	Separator      bool
}

// ProjectMenuInput is what a billing project menu shows.
type ProjectMenuInput struct {
	Choices  []string // projects offered, sorted
	Billing  string   // the billing project ("" for none)
	Location string   // the jobs' location ("" lets BigQuery choose)
	Loading  bool     // the project list is loading
	Err      error    // listing the projects failed
}

// ProjectMenu lists a billing project menu: the projects (at most
// MaxProjectItems), a note while loading, on error or when there are
// none, then Enter Project ID and Refresh Project List. A pop-up menu
// asks to choose a project when none is set; a pull-down menu starts
// with its title item (BillingLabel) and checks the billing project.
func ProjectMenu(in ProjectMenuInput, pullDown bool) []ProjectMenuItem {
	var out []ProjectMenuItem

	switch {
	case pullDown:
		out = append(out, ProjectMenuItem{Title: BillingLabel(in.Billing, in.Location), Pick: PickNone, Enabled: true})
	case in.Billing == "":
		out = append(out, ProjectMenuItem{Title: "Choose billing project…", Pick: PickNone, Enabled: true})
	}

	shown, cut := capProjects(in.Choices, in.Billing)
	for _, p := range shown {
		out = append(out, ProjectMenuItem{Title: p, Pick: PickProject, Enabled: true, Checked: pullDown && p == in.Billing})
	}

	if cut > 0 {
		out = append(out, ProjectMenuItem{Title: strconv.Itoa(cut) + " more: use Enter Project ID…", Pick: PickNone})
	}

	switch {
	case in.Loading:
		out = append(out, ProjectMenuItem{Title: "Loading projects…", Pick: PickNone})
	case in.Err != nil:
		pr := Explain(in.Err)
		out = append(out, ProjectMenuItem{Title: "⚠︎ " + pr.Title, ToolTip: pr.Detail, Pick: PickNone})
	case len(in.Choices) == 0:
		out = append(out, ProjectMenuItem{Title: "No projects found", Pick: PickNone})
	}

	return append(out,
		ProjectMenuItem{Separator: true, Pick: PickNone},
		ProjectMenuItem{Title: "Enter Project ID…", ToolTip: "Use any project you can run BigQuery jobs in", Pick: PickEnterID, Enabled: true},
		ProjectMenuItem{Title: "Refresh Project List", Pick: PickRefresh, Enabled: true},
	)
}

// capProjects keeps the first MaxProjectItems choices, swapping the last
// for the billing project when the cut would drop it, and says how many
// it left out.
func capProjects(choices []string, billing string) ([]string, int) {
	if len(choices) <= MaxProjectItems {
		return choices, 0
	}

	shown := slices.Clone(choices[:MaxProjectItems])
	if billing != "" && !slices.Contains(shown, billing) && slices.Contains(choices, billing) {
		shown[MaxProjectItems-1] = billing
		slices.Sort(shown)
	}

	return shown, len(choices) - MaxProjectItems
}

// BillingLabel names the billing project and location of the next run:
// "p · EU", "p · Auto" when BigQuery picks the location, or "No billing
// project".
func BillingLabel(project, location string) string {
	if project == "" {
		return "No billing project"
	}

	if location == "" {
		location = "Auto"
	}

	return project + " · " + location
}
