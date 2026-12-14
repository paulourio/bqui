//go:build darwin

package appkit

import (
	"testing"

	"math"

	"github.com/paulourio/bqui/internal/objc"

	"github.com/paulourio/bqui/internal/theme"
)

// New controls take the interface size; RescaleView moves existing ones
// and stops at tables, and a round trip returns every size exactly.
func TestUIFontSize(t *testing.T) {
	onMain(t, func() {
		t.Cleanup(func() { onMain(t, func() { SetUIFontSize(theme.DefaultUIFontSize) }) })

		size := func(v objc.ID) float64 { return objc.Send[float64](objc.Msg(v, "font"), "pointSize") }
		near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

		// At the default size nothing changes: the control.
		plain := Label("plain", 0)
		sized := Label("sized", 11)
		system := objc.Send[float64](objc.Cls("NSFont"), "systemFontSize")

		if size(plain) != system || size(sized) != 11 {
			t.Fatalf("default sizes = %v, %v; want %v, 11", size(plain), size(sized), system)
		}

		if SetUIFontSize(theme.DefaultUIFontSize) {
			t.Error("setting the same size reports a change")
		}

		if !SetUIFontSize(18) || UIFontSize() != 18 {
			t.Fatalf("UIFontSize = %v after SetUIFontSize(18)", UIFontSize())
		}

		ratio := 18 / theme.DefaultUIFontSize

		if got := size(Label("new", 11)); !near(got, 11*ratio) {
			t.Errorf("new 11 pt label = %v, want %v", got, 11*ratio)
		}

		if got := size(Button("OK", func() {})); !near(got, system*ratio) {
			t.Errorf("new button = %v, want %v", got, system*ratio)
		}

		// Views made at the default size, then moved: the label scales,
		// a table's own font does not.
		root := NewView()
		objc.Msg(root, "addSubview:", plain)
		objc.Msg(root, "addSubview:", sized)

		src := &fitSrc{rows: 2, wide: map[string]int{"a": 1}}
		table, done := newFitTable(t, src)
		t.Cleanup(func() { onMain(t, done) })
		objc.Msg(root, "addSubview:", table.Scroll)
		tableFont := table.FontSize()

		RescaleView(root, ratio)

		if !near(size(plain), system*ratio) || !near(size(sized), 11*ratio) {
			t.Errorf("rescaled = %v, %v; want %v, %v", size(plain), size(sized), system*ratio, 11*ratio)
		}

		// Column titles keep their size in an attributed title (the header
		// view resets cell fonts when it draws).
		fontKey, _ := attributeKeys()
		title := objc.Msg(objc.ArrayItems(objc.Msg(table.View, "tableColumns"))[0], "headerCell")
		objc.Msg(objc.Msg(table.View, "headerView"), "display")

		font := objc.Msg(objc.Msg(title, "attributedStringValue"), "attribute:atIndex:effectiveRange:", fontKey, uint64(0), objc.Nil)
		if font == objc.Nil || !near(objc.Send[float64](font, "pointSize"), headerFontSize*ratio) {
			t.Errorf("column title font = %v, want %v", font, headerFontSize*ratio)
		}

		if table.FontSize() != tableFont {
			t.Errorf("table cell font %v changed to %v: tables keep the grid size", tableFont, table.FontSize())
		}

		// Out of range sizes are clamped.
		if SetUIFontSize(100); UIFontSize() != theme.MaxUIFontSize {
			t.Errorf("SetUIFontSize(100) = %v, want the maximum %v", UIFontSize(), theme.MaxUIFontSize)
		}

		SetUIFontSize(theme.DefaultUIFontSize)
		RescaleView(root, theme.DefaultUIFontSize/18)

		if size(plain) != system || size(sized) != 11 {
			t.Errorf("round trip = %v, %v; want exactly %v, 11", size(plain), size(sized), system)
		}
	})
}

// A pop-up made at a large interface size starts at that size, as one
// made at the default size and moved there does, and comes back exactly.
func TestMenuPopUpFollowsUISize(t *testing.T) {
	onMain(t, func() {
		t.Cleanup(func() { onMain(t, func() { SetUIFontSize(theme.DefaultUIFontSize) }) })

		size := func(v objc.ID) float64 { return objc.Send[float64](objc.Msg(v, "font"), "pointSize") }
		near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

		if got := size(MenuPopUp(false)); got != popUpFontSize {
			t.Fatalf("pop-up at the default size = %v, want %v", got, popUpFontSize)
		}

		SetUIFontSize(18)

		p := MenuPopUp(false)
		if want := popUpFontSize * 18 / theme.DefaultUIFontSize; !near(size(p), want) {
			t.Errorf("pop-up made at 18 pt = %v, want %v", size(p), want)
		}

		SetUIFontSize(theme.DefaultUIFontSize)
		RescaleView(p, theme.DefaultUIFontSize/18)

		if !near(size(p), popUpFontSize) {
			t.Errorf("pop-up back at the default = %v, want %v", size(p), popUpFontSize)
		}
	})
}

// SetUIFontSize drops the bold fonts derived from the font it releases,
// and an image from redrawnImage frees its draw target with the image.
func TestUIFontSizeDropsBoldFontsAndRedrawnImageFreesTarget(t *testing.T) {
	onMain(t, func() {
		origSize := UIFontSize()
		defer SetUIFontSize(origSize)

		SetUIFontSize(13)
		oldMono := monoTextFont()
		_ = boldFont(oldMono)

		SetUIFontSize(15)
		if _, stale := boldFonts[oldMono]; stale {
			t.Errorf("boldFonts still holds freed unretained NSFont key %#x after SetUIFontSize", oldMono)
		}

		src := SymbolImage("star", "")
		beforeTargets := objc.TargetCount()
		objc.WithPool(func() {
			img := objc.Retain(redrawnImage(src, "tip", false))
			objc.Release(img)
		})
		if afterTargets := objc.TargetCount(); afterTargets != beforeTargets {
			t.Errorf("redrawnImage leaked %d BQUIActionTarget(s): before=%d after=%d", afterTargets-beforeTargets, beforeTargets, afterTargets)
		}
	})
}
