//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// A titled icon button shows glyph and title at its measured width, in
// the neutral icon tint with no underline; compact, it is the glyph alone
// at an icon button's width with the title as its tooltip. A link button
// is the control that fails these checks.
func TestTitledIconButton(t *testing.T) {
	icon := Icon{Symbol: "square.and.arrow.up"}
	title := "Export as CSV…"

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
