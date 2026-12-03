//go:build darwin

package appkit

import (
	"fmt"
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
)

// A titled icon button draws its glyph and title as one group between
// equal side paddings, the title right after the glyph, in the neutral
// icon tint with no underline, at every interface size; compact, it is
// the glyph alone at an icon button's width with the title as its
// tooltip. A link button is the control that fails these checks.
func TestTitledIconButton(t *testing.T) {
	icon := Icon{Symbol: "square.and.arrow.up"}
	title := "Export as CSV…"

	t.Cleanup(func() { onMain(t, func() { SetUIFontSize(theme.DefaultUIFontSize) }) })

	onMain(t, func() {
		type form struct {
			title, tip string
			image      bool
			pos        int64
			width      float64
		}

		read := func(b objc.ID) form {
			return form{
				objc.GoString(objc.Msg(b, "title")), objc.GoString(objc.Msg(b, "toolTip")),
				objc.Msg(b, "image") != objc.Nil, objc.Send[int64](b, "imagePosition"),
				objc.Send[Size](b, "fittingSize").Width,
			}
		}

		// The drawn layout: balanced paddings of about titledIconPad, the
		// title within AppKit's spacing of the glyph, nothing cut.
		drawn := func(name string, b objc.ID) {
			l := MeasureTitledIcon(b)
			t.Logf("%s: %+v", name, l)

			if !l.Fits || math.Abs(l.Lead-l.Trail) > 1 || l.Lead < titledIconPad-1 || l.Gap < 0 || l.Gap > titledIconGap+0.5 {
				t.Errorf("%s: drawn %+v, want lead ≈ trail ≈ %v, gap ≤ %v, fits", name, l, titledIconPad, titledIconGap)
			}
		}

		link := LinkButton(func() {})
		SetLinkTitle(link, title)

		if IsIconButton(link) || !TitleUnderlined(link) {
			t.Fatalf("control: link button is an icon button %v, underlined %v", IsIconButton(link), TitleUnderlined(link))
		}

		b := TitledIconButton(icon, title, func() {})
		full := TitledIconWidth(icon, title)

		if !IsIconButton(b) || IconTint(b) != "rest" || TitleUnderlined(b) {
			t.Errorf("icon button %v, tint %s, underlined %v", IsIconButton(b), IconTint(b), TitleUnderlined(b))
		}

		if got, want := read(b), (form{title, "", true, nsImageLeading, full}); got != want || full <= iconButtonWidth {
			t.Errorf("full: %+v, want %+v", got, want)
		}

		drawn("full", b)

		// A live font_size change: the button is re-measured when its
		// form is set again, and a large title still fits with a margin.
		for _, size := range []float64{18, 24, theme.DefaultUIFontSize} {
			SetUIFontSize(size)
			SetTitledIconCompact(b, icon, title, false)
			drawn(fmt.Sprintf("font_size %v", size), b)
		}

		SetTitledIconCompact(b, icon, title, true)

		if got, want := read(b), (form{"", title, true, nsImageOnly, iconButtonWidth}); got != want {
			t.Errorf("compact: %+v, want %+v", got, want)
		}

		if TitledIconWidth(icon, "") != iconButtonWidth {
			t.Errorf("TitledIconWidth with no title = %v", TitledIconWidth(icon, ""))
		}

		objc.Msg(b, "mouseEntered:", objc.Nil)

		if !IconHovered(b) || IconTint(b) != "hover" {
			t.Errorf("hover: fill %v tint %s", IconHovered(b), IconTint(b))
		}
	})
}

// A disabled icon button is dimmed and does not highlight on hover; once
// enabled again it hovers as before.
func TestIconButtonDisabled(t *testing.T) {
	onMain(t, func() {
		b := IconButton(Icon{Symbol: "play"}, "Run", func() {})

		hover := func() (bool, string) {
			objc.Msg(b, "mouseEntered:", objc.Nil)
			defer objc.Msg(b, "mouseExited:", objc.Nil)

			return IconHovered(b), IconTint(b)
		}

		// Control: enabled.
		if on, tint := hover(); !on || tint != "hover" || IconTint(b) != "rest" {
			t.Fatalf("enabled: hover fill %v tint %s, rest tint %s", on, tint, IconTint(b))
		}

		SetIconEnabled(b, false)

		if on, tint := hover(); on || tint != "disabled" || IconTint(b) != "disabled" || objc.Send[bool](b, "isEnabled") {
			t.Errorf("disabled: hover fill %v tint %s, rest tint %s", on, tint, IconTint(b))
		}

		SetIconEnabled(b, true)

		if on, tint := hover(); !on || tint != "hover" || IconTint(b) != "rest" {
			t.Errorf("re-enabled: hover fill %v tint %s, rest tint %s", on, tint, IconTint(b))
		}
	})
}
