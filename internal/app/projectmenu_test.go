package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// menuRows renders items as "title [pick flags]" lines for comparison.
func menuRows(items []ProjectMenuItem) []string {
	out := make([]string, 0, len(items))

	for _, it := range items {
		if it.Separator {
			out = append(out, "---")

			continue
		}

		row := fmt.Sprintf("%s [%d", it.Title, it.Pick)
		if !it.Enabled {
			row += " off"
		}

		if it.Checked {
			row += " ✓"
		}

		if it.ToolTip != "" {
			row += " tip"
		}

		if it.Warning {
			row += " ⚠"
		}

		out = append(out, row+"]")
	}

	return out
}

func TestProjectMenu(t *testing.T) {
	tail := []string{"---", "Enter Project ID… [1 tip]", "Refresh Project List [2]"}
	two := []string{"a-proj", "b-proj"}

	tests := []struct {
		name string
		in   ProjectMenuInput
		want []string
	}{
		{
			"billing set",
			ProjectMenuInput{Choices: two, Billing: "b-proj", Location: "EU"},
			[]string{"b-proj · EU [3]", "a-proj [0]", "b-proj [0 ✓]"},
		},
		{
			"no billing",
			ProjectMenuInput{Choices: two},
			[]string{"No billing project [3 tip ⚠]", "a-proj [0]", "b-proj [0]"},
		},
		{
			"loading",
			ProjectMenuInput{Billing: "b-proj", Loading: true},
			[]string{"b-proj · Auto [3]", "Loading projects… [3 off]"},
		},
		{
			"error",
			ProjectMenuInput{Choices: two, Billing: "a-proj", Err: errors.New("googleapi: Error 403: denied")},
			[]string{"a-proj · Auto [3]", "a-proj [0 ✓]", "b-proj [0]", "⚠︎ Permission denied [3 off tip]"},
		},
		{
			"none found",
			ProjectMenuInput{},
			[]string{"No billing project [3 tip ⚠]", "No projects found [3 off]"},
		},
	}

	for _, tt := range tests {
		got := menuRows(ProjectMenu(tt.in))
		if want := append(slices.Clone(tt.want), tail...); !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", tt.name, got, want)
		}
	}
}

func TestProjectMenuCap(t *testing.T) {
	projects := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("p-%04d", i)
		}

		return out
	}

	count := func(items []ProjectMenuItem) (n int, more string, has func(string) bool) {
		for _, it := range items {
			if it.Pick == PickProject {
				n++
			}

			if strings.Contains(it.Title, " more: ") {
				more = it.Title
			}
		}

		return n, more, func(p string) bool {
			return slices.ContainsFunc(items, func(it ProjectMenuItem) bool { return it.Pick == PickProject && it.Title == p })
		}
	}

	// Control: exactly the cap lists every project, with no note.
	if n, more, _ := count(ProjectMenu(ProjectMenuInput{Choices: projects(MaxProjectItems)})); n != MaxProjectItems || more != "" {
		t.Errorf("%d projects: listed %d, note %q", MaxProjectItems, n, more)
	}

	// Past the cap, the billing project at position 250 is still listed.
	in := ProjectMenuInput{Choices: projects(300), Billing: "p-0250"}
	if n, more, has := count(ProjectMenu(in)); n != MaxProjectItems || more != "100 more: use Enter Project ID…" || !has("p-0250") {
		t.Errorf("300 projects: listed %d, note %q, billing listed %v", n, more, has("p-0250"))
	}
}

func TestBillingLabel(t *testing.T) {
	for _, tt := range []struct{ project, location, want string }{
		{"bqui-demo", "", "bqui-demo · Auto"},
		{"bqui-demo", "EU", "bqui-demo · EU"},
		{"", "EU", "No billing project"},
	} {
		if got := BillingLabel(tt.project, tt.location); got != tt.want {
			t.Errorf("BillingLabel(%q, %q) = %q, want %q", tt.project, tt.location, got, tt.want)
		}
	}
}
