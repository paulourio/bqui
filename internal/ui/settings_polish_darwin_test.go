//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
)

// TestSettingsWindowPolish checks the Settings window's macOS touches: the
// search field takes the keys when it opens (no focus ring on the User
// tab), the shown section's sidebar link sits in a filled pill and no other
// does, and Font Size has a stepper bounded like the setting.
func TestSettingsWindowPolish(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	onMain(t, func() {
		s.ShowPreferences()

		p := s.prefs
		defer objc.Msg(p.window, "orderOut:", objc.Nil)

		fr := objc.Msg(p.window, "firstResponder")
		if fr != p.search && objc.Msg(fr, "delegate") != p.search {
			t.Errorf("Settings opens with %s first responder, want the search field",
				objc.GoString(objc.Msg(objc.Msg(fr, "className"), "description")))
		}

		pn := p.pane
		if pn == nil || len(pn.pills) != len(pn.links) || len(pn.links) == 0 {
			t.Fatalf("Settings sidebar: %d links, %d pills", len(pn.links), len(pn.pills))
		}

		p.emphasize(pn, pn.sections[1])

		for i, title := range pn.sections {
			alpha := objc.Send[float64](objc.Msg(pn.pills[i].View, "fillColor"), "alphaComponent")
			if want := title == pn.current; (alpha > 0.1) != want {
				t.Errorf("section %q pill fill alpha %.2f, shown section %q", title, alpha, pn.current)
			}
		}

		row := p.rowFor(pn, "ui.appearance.font_size")
		if row == nil || row.stepper == objc.Nil {
			t.Fatal("Font Size has no stepper")
		}

		lo, hi := objc.Send[float64](row.stepper, "minValue"), objc.Send[float64](row.stepper, "maxValue")
		if lo != theme.MinUIFontSize || hi != theme.MaxUIFontSize {
			t.Errorf("Font Size stepper %v…%v, want %v…%v", lo, hi, theme.MinUIFontSize, theme.MaxUIFontSize)
		}

		if v := objc.Send[float64](row.stepper, "doubleValue"); v != theme.DefaultUIFontSize {
			t.Errorf("Font Size stepper at %v, want the effective %v", v, theme.DefaultUIFontSize)
		}

		// A wide-ranged number is typed: no stepper.
		for path, r := range pn.rows {
			if r.stepper != objc.Nil && r.setting.Max != nil && r.setting.Min != nil && *r.setting.Max-*r.setting.Min > stepperMaxRange {
				t.Errorf("%s has a stepper over a %v-wide range", path, *r.setting.Max-*r.setting.Min)
			}
		}
	})
}
