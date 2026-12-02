//go:build darwin

package appkit

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// Families every stock Mac has (checked on macOS 26 and 27): Menlo is
// monospaced with an italic face; Skia has fixed-width digits only when
// asked for them (tnum); Bradley Hand's digits vary even then.
const (
	monoFamily    = "Menlo"
	tnumFamily    = "Skia"
	varyingFamily = "Bradley Hand"
	missingFamily = "No Such Family 4f1c"
)

// The system's grid fonts have digits of one width at every zoom size;
// plain systemFont (the control) does not.
func TestGridDefaultFontsFixedDigits(t *testing.T) {
	onMain(t, func() {
		for _, size := range []float64{8, 9.5, 12, 13, 20, 32} {
			fs := fontsAt("", size)
			if !fs.installed || !fs.fixedDigits {
				t.Errorf("system grid font at %v: installed %v, fixed digits %v", size, fs.installed, fs.fixedDigits)
			}

			if !hasFixedDigits(fs.measureMono) {
				t.Errorf("system mono grid font at %v: digits vary", size)
			}
		}

		objc.WithPool(func() {
			plain := objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", 12.0)
			if hasFixedDigits(fontAttributesAutoreleased(plain)) {
				t.Error("control: systemFont's digits measured as one width")
			}
		})
	})
}

// GridFontStatus tells a missing family and one whose digits vary from
// usable ones; tnum gives a proportional font fixed digits.
func TestGridFontStatus(t *testing.T) {
	onMain(t, func() {
		for _, c := range []struct {
			family           string
			installed, fixed bool
		}{
			{"", true, true},
			{monoFamily, true, true},
			{tnumFamily, true, true},
			{varyingFamily, true, false},
			{missingFamily, false, true}, // drawn in the system fonts
		} {
			installed, fixed := GridFontStatus(c.family)
			if installed != c.installed || fixed != c.fixed {
				t.Errorf("GridFontStatus(%q) = %v, %v; want %v, %v", c.family, installed, fixed, c.installed, c.fixed)
			}
		}

		// The control: without the tnum request Skia's digits vary.
		objc.WithPool(func() {
			fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")
			if hasFixedDigits(fontAttributesAutoreleased(familyFont(fm, tnumFamily, 0, 12))) {
				t.Errorf("control: %s's digits are one width without tnum", tnumFamily)
			}
		})
	})
}

// fontFamilyName returns a font's family name.
func fontFamilyName(font objc.ID) string { return objc.GoString(objc.Msg(font, "familyName")) }

// A table in a family draws, measures, fits and sizes its rows in it, and
// goes back to the system fonts with "". A missing family draws in the
// system fonts.
func TestTableFontFamily(t *testing.T) {
	src := &fitSrc{rows: 10, wide: map[string]int{"a": 2}}

	var (
		tbl  *Table
		done func()
	)

	onMain(t, func() {
		tbl, done = newFitTable(t, src)
		t.Cleanup(func() { onMain(t, done) })
	})

	cellFont := func(c CellText) objc.ID {
		return objc.Msg(objc.Msg(tbl.gridCell(tbl.View, c, 0), "textField"), "font")
	}

	onMain(t, func() {
		size := tbl.FontSize()
		sysFit, sysLine := tbl.FitWidth("a"), tbl.LineHeight()

		tbl.SetFontFamily(monoFamily)

		if got := tbl.FontFamily(); got != monoFamily {
			t.Errorf("FontFamily = %q, want %q", got, monoFamily)
		}

		fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")

		regular := cellFont(CellText{Text: "x"})
		italic := cellFont(CellText{Text: "null", Italic: true})
		mono := cellFont(CellText{Text: "{}", Mono: true})

		for _, c := range []struct {
			name string
			font objc.ID
			size float64
		}{{"regular", regular, size}, {"italic", italic, size}, {"mono", mono, size - 1}} {
			if fam, sz := fontFamilyName(c.font), objc.Send[float64](c.font, "pointSize"); fam != monoFamily || sz != c.size {
				t.Errorf("%s cell font = %s %v, want %s %v", c.name, fam, sz, monoFamily, c.size)
			}
		}

		if objc.Send[uint64](fm, "traitsOfFont:", italic)&italicFontMask == 0 {
			t.Error("italic cell font is not italic")
		}

		wide := strings.Repeat("W", 20)
		if got, want := tbl.MeasureTextWidth(wide, false), measureAt(monoFamily, size, wide, false); got != want || got == measureAt("", size, wide, false) {
			t.Errorf("MeasureTextWidth = %v, want %s's %v (not the system's)", got, monoFamily, want)
		}

		if got := tbl.FitWidth("a"); got == sysFit {
			t.Errorf("FitWidth(a) = %v in %s, the system font's width", got, monoFamily)
		}

		if got, want := tbl.LineHeight(), textHeight(fontsAt(monoFamily, size).regular); got != want {
			t.Errorf("LineHeight = %v, want %v", got, want)
		}

		tbl.SetFontFamily(missingFamily)

		if fam, want := fontFamilyName(cellFont(CellText{Text: "x"})), fontFamilyName(fontsAt("", size).regular); fam != want {
			t.Errorf("missing family's cell font = %s, want the system's %s", fam, want)
		}

		tbl.SetFontFamily("")

		if f := cellFont(CellText{Text: "x"}); f != fontsAt("", size).regular {
			t.Errorf("after SetFontFamily(\"\") the cell font is %s, not the system grid font", fontFamilyName(f))
		}

		if got := tbl.LineHeight(); got != sysLine {
			t.Errorf("LineHeight back in the system font = %v, want %v", got, sysLine)
		}
	})
}

// A scan lists the families, sorted, with their flags; a call during a
// scan joins it, and both callers get the list.
func TestScanFontFamilies(t *testing.T) {
	lists := make(chan []FontFamily, 2)

	onMain(t, func() {
		ScanFontFamilies(func(l []FontFamily) { lists <- l })
		ScanFontFamilies(func(l []FontFamily) { lists <- l })
	})

	var got [][]FontFamily

	for range 2 {
		select {
		case l := <-lists:
			got = append(got, l)
		case <-time.After(30 * time.Second):
			t.Fatal("the scan did not end")
		}
	}

	if !slices.Equal(got[0], got[1]) {
		t.Error("the joined scan got a different list")
	}

	list := got[0]
	if !slices.IsSortedFunc(list, func(a, b FontFamily) int { return strings.Compare(a.Name, b.Name) }) {
		t.Error("the list is not sorted")
	}

	want := map[string]FontFamily{
		monoFamily:    {Name: monoFamily, Monospaced: true, FixedDigits: true},
		tnumFamily:    {Name: tnumFamily, FixedDigits: true},
		varyingFamily: {Name: varyingFamily},
	}

	for _, f := range list {
		if strings.HasPrefix(f.Name, ".") {
			t.Errorf("private family %q listed", f.Name)
		}

		if w, ok := want[f.Name]; ok {
			if f != w {
				t.Errorf("%+v, want %+v", f, w)
			}

			delete(want, f.Name)
		}
	}

	for name := range want {
		t.Errorf("%s is not listed", name)
	}

	onMain(t, func() {
		if l, ok := FontFamilies(); !ok || !slices.Equal(l, list) {
			t.Errorf("FontFamilies() = %d families, %v; want the scan's %d", len(l), ok, len(list))
		}
	})
}

// familyNames leaves out private names and stops at the limit; the control
// limit keeps every public name.
func TestFamilyNamesBound(t *testing.T) {
	onMain(t, func() {
		objc.WithPool(func() {
			names := []objc.ID{objc.String("B"), objc.String(".Private"), objc.String("A"), objc.String("C")}

			if got := familyNames(names, 2); !slices.Equal(got, []string{"B", "A"}) {
				t.Errorf("limit 2: %q", got)
			}

			if got := familyNames(names, 10); !slices.Equal(got, []string{"B", "A", "C"}) {
				t.Errorf("limit 10 (control): %q", got)
			}
		})
	})
}
