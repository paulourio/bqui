//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// An object without detail rows says so on the Details tab instead of
// showing bare Property/Value headers; one with rows shows the list.
func TestInspectorDetailsEmpty(t *testing.T) {
	s := newReleaseShell(t)

	for _, c := range []struct {
		name     string
		sections []app.Section
		empty    bool
	}{
		{"no sections", nil, true},
		{"titles only", []app.Section{{Title: "Statistics"}}, true},
		{"rows", []app.Section{{Title: "Stage", Rows: []app.Detail{{Key: "Records read", Value: "10"}}}}, false},
		{"no sections again", nil, true},
	} {
		var (
			text  string
			shown bool
		)

		onMain(t, func() {
			s.Inspector.ShowSections("x", "", c.sections)
			text, shown = s.Inspector.DetailsEmptyText()
		})

		if c.empty && (text != "No details to show." || !shown) {
			t.Errorf("%s: note %q shown %v, want \"No details to show.\" shown", c.name, text, shown)
		}

		if !c.empty && shown {
			t.Errorf("%s: note %q shown over %d rows", c.name, text, len(c.sections[0].Rows))
		}
	}
}
