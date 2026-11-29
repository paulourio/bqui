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

		out = append(out, row+"]")
	}

	return out
}

func TestProjectMenu(t *testing.T) {
	tail := []string{"---", "Enter Project ID… [1 tip]", "Refresh Project List [2]"}
	two := []string{"a-proj", "b-proj"}

	tests := []struct {
		name     string
		in       ProjectMenuInput
		pullDown bool
		want     []string
	}{
		{
			"pop-up, billing set",
			ProjectMenuInput{Choices: two, Billing: "b-proj"},
			false,
			[]string{"a-proj [0]", "b-proj [0]"},
		},
		{
			"pop-up, no billing",
			ProjectMenuInput{Choices: two},
			false,
			[]string{"Choose billing project… [3]", "a-proj [0]", "b-proj [0]"},
		},
		{
			"pop-up, loading",
			ProjectMenuInput{Billing: "b-proj", Loading: true},
			false,
			[]string{"Loading projects… [3 off]"},
		},
		{
			"pop-up, error",
			ProjectMenuInput{Choices: two, Billing: "a-proj", Err: errors.New("googleapi: Error 403: denied")},
			false,
			[]string{"a-proj [0]", "b-proj [0]", "⚠︎ Permission denied [3 off tip]"},
		},
		{
			"pop-up, none found",
			ProjectMenuInput{},
			false,
			[]string{"Choose billing project… [3]", "No projects found [3 off]"},
		},
		{
			"pull-down, billing set",
			ProjectMenuInput{Choices: two, Billing: "b-proj", Location: "EU"},
			true,
			[]string{"b-proj · EU [3]", "a-proj [0]", "b-proj [0 ✓]"},
		},
		{
			"pull-down, no billing",
			ProjectMenuInput{Choices: two},
			true,
			[]string{"No billing project [3]", "a-proj [0]", "b-proj [0]"},
		},
	}

	for _, tt := range tests {
		got := menuRows(ProjectMenu(tt.in, tt.pullDown))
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
	if n, more, _ := count(ProjectMenu(ProjectMenuInput{Choices: projects(MaxProjectItems)}, false)); n != MaxProjectItems || more != "" {
		t.Errorf("%d projects: listed %d, note %q", MaxProjectItems, n, more)
	}

	// Past the cap, the billing project at position 250 is still listed.
	in := ProjectMenuInput{Choices: projects(300), Billing: "p-0250"}
	for _, pullDown := range []bool{false, true} {
		n, more, has := count(ProjectMenu(in, pullDown))
		if n != MaxProjectItems || more != "100 more: use Enter Project ID…" || !has("p-0250") {
			t.Errorf("300 projects (pull-down %v): listed %d, note %q, billing listed %v", pullDown, n, more, has("p-0250"))
		}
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
