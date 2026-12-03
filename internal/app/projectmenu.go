package app

import (
	"errors"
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
	Warning        bool // shown with a warning sign: no billing project
}

// ProjectMenuInput is what a billing project menu shows.
type ProjectMenuInput struct {
	Choices  []string   // projects offered, sorted
	Billing  string     // the billing project ("" for none)
	Location string     // the jobs' location ("" lets BigQuery choose)
	Load     RetryState // where listing the projects stands
}

// noBillingTip explains the warning a menu without a billing project shows.
const noBillingTip = "No billing project: queries cannot run until you choose one here."

// ProjectMenu lists the billing project pull-down: its title item
// (BillingLabel, a warning when no project is set), the projects (at
// most MaxProjectItems) with the billing project checked, a note while
// loading, while waiting to try again, on error or when there are none,
// then Enter Project ID and Refresh Project List.
func ProjectMenu(in ProjectMenuInput) []ProjectMenuItem {
	head := ProjectMenuItem{Title: BillingLabel(in.Billing, in.Location), Pick: PickNone, Enabled: true}
	if in.Billing == "" {
		head.Warning, head.ToolTip = true, noBillingTip
	}

	out := []ProjectMenuItem{head}

	shown, cut := capProjects(in.Choices, in.Billing)
	for _, p := range shown {
		out = append(out, ProjectMenuItem{Title: p, Pick: PickProject, Enabled: true, Checked: p == in.Billing})
	}

	if cut > 0 {
		out = append(out, ProjectMenuItem{Title: strconv.Itoa(cut) + " more: use Enter Project ID…", Pick: PickNone})
	}

	if note, ok := loadNote(in.Load); ok {
		out = append(out, note)
	} else if len(in.Choices) == 0 {
		out = append(out, ProjectMenuItem{Title: "No projects found", Pick: PickNone})
	}

	return append(out,
		ProjectMenuItem{Separator: true, Pick: PickNone},
		ProjectMenuItem{Title: "Enter Project ID…", ToolTip: "Use any project you can run BigQuery jobs in", Pick: PickEnterID, Enabled: true},
		ProjectMenuItem{Title: "Refresh Project List", Pick: PickRefresh, Enabled: true},
	)
}

// loadNote is the menu's note on the project list's load: loading (with
// the try past the first), waiting to try again, or the failure, naming
// the cap once the retries gave up.
func loadNote(st RetryState) (ProjectMenuItem, bool) {
	switch {
	case st.Running:
		return ProjectMenuItem{Title: "Loading projects…" + TryOf(st), Pick: PickNone}, true
	case st.Waiting:
		pr := Explain(st.Err)
		next := " · trying again (" + strconv.Itoa(st.Try+1) + " of " + strconv.Itoa(st.Tries) + ")"

		return ProjectMenuItem{Title: "⚠︎ " + pr.Title + next, ToolTip: pr.Detail, Pick: PickNone}, true
	case st.Err != nil:
		pr := Explain(st.Err)
		item := ProjectMenuItem{Title: "⚠︎ " + pr.Title, ToolTip: pr.Detail, Pick: PickNone}

		if re, ok := errors.AsType[*RetriesError](st.Err); ok {
			item.Title += " · " + GaveUpText(re.Tries)
			item.ToolTip += "\n" + pr.Hint
		}

		return item, true
	}

	return ProjectMenuItem{}, false
}

// TryOf is " (try n of m)" while a try past the first runs, else "".
func TryOf(st RetryState) string {
	if !st.Running || st.Try <= 1 {
		return ""
	}

	return " (try " + strconv.Itoa(st.Try) + " of " + strconv.Itoa(st.Tries) + ")"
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
