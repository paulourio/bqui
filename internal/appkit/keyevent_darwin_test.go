//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestNewKeyEventKeyCode checks that the key code and flags reach the event
// on the real target. On arm64 an unpacked call reads keyCode as 0, which
// made F2 and the layout probe of the smoke keys miss.
func TestNewKeyEventKeyCode(t *testing.T) {
	const command = 1 << 20

	for _, tc := range []struct {
		typ   uint64
		flags uint64
		chars string
		code  uint16
	}{
		{EventKeyDown, 0, "a", 0}, // control: code 0 must stay 0
		{EventKeyDown, 0, "", KeyF2},
		{EventKeyUp, 0, "", 125},
		{EventKeyDown, command, "=", 24},
		{EventKeyDown, 0, "", 127},
	} {
		ev := NewKeyEvent(tc.typ, tc.flags, 0, tc.chars, tc.code)
		if ev == objc.Nil {
			t.Fatalf("code %d: no event", tc.code)
		}

		if got := objc.Send[uint64](ev, "type"); got != tc.typ {
			t.Errorf("code %d: type %d, want %d", tc.code, got, tc.typ)
		}

		if got := objc.Send[uint16](ev, "keyCode"); got != tc.code {
			t.Errorf("keyCode %d, want %d", got, tc.code)
		}

		if got := objc.Send[bool](ev, "isARepeat"); got {
			t.Errorf("code %d: isARepeat true, want false", tc.code)
		}

		if got := objc.Send[uint64](ev, "modifierFlags") & command; got != tc.flags {
			t.Errorf("code %d: command flag %#x, want %#x", tc.code, got, tc.flags)
		}

		if got := objc.GoString(objc.Msg(ev, "characters")); got != tc.chars {
			t.Errorf("code %d: characters %q, want %q", tc.code, got, tc.chars)
		}
	}
}
