//go:build darwin

package objc

import (
	"fmt"
	"os"
	"reflect"
	"runtime"

	"github.com/ebitengine/purego"
)

// checkShapes turns on checkArgShapes for messages that go through purego
// (the slow paths of Msg, Send and SendSuperOf). Release builds skip it at
// the cost of one load. The test binaries of objc, appkit and ui turn it
// on in TestMain (SetArgShapeCheck), so make vm-test runs their messages
// with it; BQUI_OBJC_CHECK_ARGS=1 at launch turns it on in the app.
var checkShapes = os.Getenv("BQUI_OBJC_CHECK_ARGS") == "1"

// SetArgShapeCheck turns the argument shape check of the purego paths on
// or off. Call it before any message is sent (a TestMain).
func SetArgShapeCheck(on bool) { checkShapes = on }

// Argument registers of the arm64 calling convention (AAPCS64): x0-x7 for
// integers and pointers, v0-v7 for floating-point values.
const (
	arm64IntRegs   = 8
	arm64FloatRegs = 8
)

// checkArgShapes panics, naming sel, when purego v0.11.3 would put a
// message's argument where an Apple arm64 callee does not read it:
//
//   - On the stack, Apple's ABI packs arguments at their own size and
//     alignment, while purego gives each a full 8-byte slot. The two agree
//     until an argument narrower than 8 bytes is followed by another stack
//     argument aligned below 8 (a BOOL then a uint16, say); a narrow last
//     argument, or one followed by a pointer, lands where the callee looks.
//   - A homogeneous floating-point aggregate (a Point, Size or Rect) that
//     starts in the float registers but does not fit them: AAPCS64 puts it
//     all on the stack, purego splits it.
//
// The receiver and selector take x0 and x1. Other architectures pass
// every shape bqui uses correctly.
func checkArgShapes(sel string, args []any) {
	if runtime.GOARCH != "arm64" {
		return
	}

	if err := arm64ArgShapes(args); err != nil {
		panic(fmt.Sprintf("objc: %s: %v", sel, err))
	}
}

// arm64ArgShapes is checkArgShapes' rule: nil when purego places every
// argument where the callee reads it.
func arm64ArgShapes(args []any) error {
	regs := arm64Regs{ints: 2} // self and _cmd

	for i, arg := range args {
		if err := regs.place(arg); err != nil {
			return fmt.Errorf("argument %d (%T) %w", i, arg, err)
		}
	}

	return nil
}

// arm64Regs counts the argument registers taken so far, and the stack
// offset of the next stack argument both ways: as Apple's ABI packs it
// (apple) and as purego writes it (purego, in 8-byte slots).
type arm64Regs struct {
	ints, floats  int
	apple, purego uintptr
}

// place takes the registers or stack space arg needs, or reports why
// purego would misplace it.
func (r *arm64Regs) place(arg any) error {
	if arg == nil {
		return r.placeInt(8, 8) // a nil interface goes as a zero word
	}

	t := reflect.TypeOf(arg)

	switch t.Kind() {
	case reflect.Float32, reflect.Float64:
		if r.floats < arm64FloatRegs {
			r.floats++

			return nil
		}

		return r.stack(t.Size(), uintptr(t.Align()))
	case reflect.Struct:
		return r.placeStruct(t)
	default:
		return r.placeInt(t.Size(), uintptr(t.Align()))
	}
}

func (r *arm64Regs) placeInt(size, align uintptr) error {
	if r.ints < arm64IntRegs {
		r.ints++

		return nil
	}

	return r.stack(size, align)
}

// placeStruct takes the registers of a struct argument: float registers
// for a homogeneous floating-point aggregate, integer ones for any other,
// or the stack.
func (r *arm64Regs) placeStruct(t reflect.Type) error {
	if n := hfaMembers(t); n > 0 {
		switch {
		case r.floats+n <= arm64FloatRegs:
			r.floats += n

			return nil
		case r.floats < arm64FloatRegs:
			return fmt.Errorf("starts at float register %d and does not fit, which purego splits on arm64", r.floats)
		default:
			return r.stack(t.Size(), uintptr(t.Align()))
		}
	}

	if t.Size() > 16 { // passed by reference
		return r.placeInt(8, 8)
	}

	words := int(t.Size()+7) / 8
	if r.ints+words <= arm64IntRegs {
		r.ints += words

		return nil
	}

	r.ints = arm64IntRegs // the whole struct goes on the stack

	return r.stack(t.Size(), uintptr(t.Align()))
}

// stack places a stack argument of size and align both ways and reports a
// mismatch.
func (r *arm64Regs) stack(size, align uintptr) error {
	align = max(align, 1)
	apple := (r.apple + align - 1) &^ (align - 1)

	if apple != r.purego {
		return fmt.Errorf("goes at stack offset %d, where purego writes it at %d", apple, r.purego)
	}

	r.apple = apple + size
	r.purego += (size + 7) &^ 7

	return nil
}

// selName is sel's name (sel_getName), for checkArgShapes' panic.
func selName(sel SEL) string {
	fn, err := Symbol(LibObjC, "sel_getName")
	if err != nil {
		return fmt.Sprintf("selector %#x", uintptr(sel))
	}

	p, _, _ := purego.SyscallN(fn, uintptr(sel))

	return cString(p)
}

// hfaMembers is the number of members of t when it is a homogeneous
// floating-point aggregate of float64s (1 to 4, nested structs flattened),
// and 0 otherwise.
func hfaMembers(t reflect.Type) int {
	n := 0

	var walk func(t reflect.Type) bool

	walk = func(t reflect.Type) bool {
		switch t.Kind() {
		case reflect.Float64:
			n++

			return true
		case reflect.Struct:
			for f := range t.Fields() {
				if !walk(f.Type) {
					return false
				}
			}

			return t.NumField() > 0
		case reflect.Array:
			for range t.Len() {
				if !walk(t.Elem()) {
					return false
				}
			}

			return t.Len() > 0
		default:
			return false
		}
	}

	if !walk(t) || n > 4 {
		return 0
	}

	return n
}
