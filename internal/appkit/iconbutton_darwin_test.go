//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// A disabled icon button is dimmed and does not highlight on hover; once
// enabled again it hovers as before.
func TestIconButtonDisabled(t *testing.T) {
	onMain(t, func() {
		b := IconButton(SymbolImage("play", "Run"), "Run", func() {})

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
