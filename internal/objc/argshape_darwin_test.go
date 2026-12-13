//go:build darwin

package objc

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// The test binaries run the argument shape check on every purego message.
func TestArgShapeCheckOnInTests(t *testing.T) {
	if !checkShapes {
		t.Fatal("the argument shape check is off in the objc test binary (TestMain)")
	}
}

// arm64ArgShapes refuses what purego v0.11.3 lays out wrongly on arm64 and
// accepts the shapes bqui sends (controls).
func TestArm64ArgShapes(t *testing.T) {
	type rect struct{ X, Y, W, H float64 }

	type point struct{ X, Y float64 }

	type f32pair struct{ A, B float32 }

	type threeInt32 struct{ A, B, C int32 }

	words := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = uint64(i)
		}

		return out
	}

	for _, tc := range []struct {
		name string
		args []any
		bad  string // "" accepts
	}{
		// NSEvent's isARepeat: then keyCode: on the stack: Apple packs the
		// uint16 at offset 2, purego writes it at 8 (NewKeyEvent packs
		// both into one word instead).
		{"isARepeat then keyCode on the stack", append(words(6), false, uint16(36)), "argument 7 (uint16) goes at stack offset 2, where purego writes it at 8"},
		{"two int32 on the stack", append(words(6), int32(1), int32(2)), "argument 7 (int32) goes at stack offset 4"},
		{"two float32 past d7", []any{1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, float32(9), float32(10)}, "argument 9 (float32) goes at stack offset 4"},
		{"Rect from d5", []any{1.0, 2.0, 3.0, 4.0, 5.0, rect{}}, "starts at float register 5"},
		{"Rect from d6", []any{point{}, point{}, point{}, rect{}}, "starts at float register 6"},
		{"8 words, the last two on the stack", words(8), ""},
		{"a narrow last argument on the stack", append(words(9), int32(5)), ""},
		{"a bool then a pointer on the stack", append(words(6), true, ID(0)), ""},
		// RenderImage's initWithBitmapDataPlanes:…: isPlanar (a BOOL) is
		// the first stack argument and a pointer and two words follow.
		{"initWithBitmapDataPlanes: (image_darwin.go)", []any{uintptr(0), int64(1), int64(1), int64(8), int64(4), true, false, ID(0), int64(0), int64(0)}, ""},
		{"int32 in a register", append(words(5), int32(5)), ""},
		{"Rect in d4-d7", []any{1.0, 2.0, 3.0, 4.0, rect{}}, ""},
		{"Rect after d7, all on the stack", []any{1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, rect{}}, ""},
		// A two-word struct from x7: AAPCS64 puts it all on the stack,
		// purego splits it between x7 and the stack.
		{"NSRange from x7", append(words(5), Range{}), "argument 5 (objc.Range) starts at x7"},
		{"NSRange in x6-x7", append(words(4), Range{}), ""},
		// float32 aggregates take float registers too.
		{"two float32s from s7", []any{1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, f32pair{}}, "starts at float register 7"},
		{"two float32s in s6-s7", []any{1.0, 2.0, 3.0, 4.0, 5.0, 6.0, f32pair{}}, ""},
		// A 12-byte struct on the stack takes 16 bytes (AAPCS64 C.16), so
		// a narrow argument after it lands where purego writes it.
		{"12-byte struct then an int32 on the stack", append(words(6), threeInt32{}, int32(1)), ""},
		{"mouseEventWithType: (click_darwin.go)", []any{uint64(3), point{}, uint64(0), float64(0), int64(7), ID(0), int64(0), int64(1), float32(1)}, ""},
	} {
		err := arm64ArgShapes(tc.args)

		switch {
		case tc.bad == "" && err != nil:
			t.Errorf("%s: refused: %v", tc.name, err)
		case tc.bad != "" && (err == nil || !strings.Contains(err.Error(), tc.bad)):
			t.Errorf("%s: got %v, want an error with %q", tc.name, err, tc.bad)
		}
	}
}

// A message whose arguments purego would misplace panics before the call,
// naming the selector; 8 word-sized arguments, two of them on the stack,
// go through (control). Both are sent to nil, which runs no method.
func TestMsgPanicsOnMisplacedArgument(t *testing.T) {
	if runtime.GOARCH != "arm64" {
		t.Skip("the check applies to arm64")
	}

	const sel = "a:b:c:d:e:f:g:h:i:j:"

	send := func(args ...any) (msg string) {
		defer func() {
			if r := recover(); r != nil {
				msg = fmt.Sprint(r)
			}
		}()

		Msg(Nil, sel, args...)

		return ""
	}

	args := make([]any, 10)
	for i := range args {
		args[i] = uint64(i)
	}

	args[8], args[9] = false, uint16(9) // isARepeat:, keyCode:

	if got := send(args...); !strings.Contains(got, sel) || !strings.Contains(got, "argument 9 (uint16)") {
		t.Fatalf("a BOOL then a uint16 on the stack: panic %q, want one naming %s and argument 9", got, sel)
	}

	if got := send(args[:8]...); got != "" {
		t.Fatalf("control: 8 word-sized arguments panicked: %s", got)
	}

	if got := func() (msg string) {
		defer func() {
			if r := recover(); r != nil {
				msg = fmt.Sprint(r)
			}
		}()

		Send[uint64](Nil, sel, args...)

		return ""
	}(); !strings.Contains(got, "argument 9") {
		t.Fatalf("Send with a BOOL then a uint16 on the stack: panic %q, want the shape check", got)
	}
}

// An override registered with a Go func takes the inherited method's type
// encoding, and a func whose result does not match it is refused.
func TestOverrideTakesInheritedEncoding(t *testing.T) {
	cls := LazyClass("BQUITestOverrideView", "NSView", nil, func() []Method {
		return []Method{
			{Sel: "hitTest:", Fn: func(ID, SEL) ID { return Nil }},
			{Sel: "mouseDown:", Fn: func(ID, SEL, ID) {}},
		}
	})()

	for sel, want := range map[string]string{"hitTest:": inheritedTypes(Cls("NSView"), "hitTest:"), "mouseDown:": inheritedTypes(Cls("NSView"), "mouseDown:")} {
		if got := inheritedTypes(cls, sel); got == "" || got != want {
			t.Errorf("%s encoding = %q, want NSView's %q", sel, got, want)
		}
	}

	if got := signature(inheritedTypes(cls, "hitTest:")); !strings.Contains(got, "{CGPoint=dd}") {
		t.Errorf("hitTest: encoding %q lost its CGPoint argument", got)
	}

	_, err := RegisterClass("BQUITestBadOverrideView", "NSView", nil, []Method{
		{Sel: "mouseDown:", Fn: func(ID, SEL, ID) ID { return Nil }},
	})
	if err == nil || !strings.Contains(err.Error(), "mouseDown:") {
		t.Fatalf("a mouseDown: returning ID registered: %v", err)
	}

	if Cls("BQUITestBadOverrideView") != Nil {
		t.Error("a refused class was left registered")
	}
}
