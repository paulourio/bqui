//go:build darwin

package appkit

import (
	"runtime"

	"github.com/paulourio/bqui/internal/objc"
)

// NSEvent event types.
const (
	EventLeftMouseDown  uint64 = 1
	EventRightMouseDown uint64 = 3
	EventKeyDown        uint64 = 10
	EventKeyUp          uint64 = 11
	EventOtherMouseDown uint64 = 25
)

// NewKeyEvent returns a synthetic key event of type typ (EventKeyDown or
// EventKeyUp) for the window numbered window, as the keyboard would send it:
// chars are both its characters and its characters without modifiers, code
// is the virtual key code. Smoke checks and tests use it.
//
// The constructor takes more integer arguments than there are registers,
// so isARepeat (a BOOL) and keyCode (an unsigned short) go on the stack.
// Apple's arm64 ABI packs stack arguments at their natural size (isARepeat
// at offset 0, keyCode at offset 2), while objc.Msg gives each one an
// 8-byte slot, which left keyCode reading 0 on arm64. There both go in one
// slot with that layout; amd64 takes a slot each.
func NewKeyEvent(typ, flags uint64, window int64, chars string, code uint16) objc.ID {
	args := []any{typ, Point{}, flags, float64(0), window, objc.Nil, objc.String(chars), objc.String(chars)}
	if runtime.GOARCH == "arm64" {
		args = append(args, uint64(code)<<16) // isARepeat NO at byte 0, keyCode at byte 2
	} else {
		args = append(args, false, code)
	}

	return objc.Msg(objc.Cls("NSEvent"),
		"keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:",
		args...)
}
