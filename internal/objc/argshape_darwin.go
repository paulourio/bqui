//go:build darwin

package objc

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"testing"

	"github.com/ebitengine/purego"
)

// checkShapes turns on checkArgShapes for messages that go through purego
// (the slow paths of Msg, Send and SendSuperOf). It is on in test
// binaries, so make vm-test runs every message with it; release builds
// skip it at the cost of one load. SetArgShapeCheck turns it on in a
// debug build.
var checkShapes = testing.Testing()

// SetArgShapeCheck turns the argument shape check of the purego paths on
// or off (debug builds; tests have it on). Call it before any message.
func SetArgShapeCheck(on bool) { checkShapes = on }

// Argument registers of the arm64 calling convention (AAPCS64): x0-x7 for
// integers and pointers, v0-v7 for floating-point values.
const (
	arm64IntRegs   = 8
	arm64FloatRegs = 8
)

// checkArgShapes panics, naming sel, when a message's arguments take a
// shape purego v0.11.3 lays out wrongly on darwin/arm64: an integer or
// float narrower than 64 bits that spills to the stack (Apple's ABI packs
// stack arguments at their own size, purego gives each a full slot), or
// a homogeneous floating-point aggregate (a Point, Size or Rect) that
// starts in the float registers but does not fit them (AAPCS64 puts it all
// on the stack, purego splits it). The receiver and selector take x0 and
// x1. Other architectures pass every shape bqui uses correctly.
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

// arm64Regs counts the argument registers taken so far.
type arm64Regs struct{ ints, floats int }

var errNarrowSpill = errors.New("spills to the stack below 64 bits, which purego misplaces on arm64")

// place takes the registers arg needs, or reports why purego would
// misplace it.
func (r *arm64Regs) place(arg any) error {
	if arg == nil {
		r.ints++ // a nil interface goes as a zero word

		return nil
	}

	t := reflect.TypeOf(arg)

	switch t.Kind() {
	case reflect.Float32, reflect.Float64:
		if r.floats >= arm64FloatRegs && t.Size() < 8 {
			return errNarrowSpill
		}

		r.floats++
	case reflect.Struct:
		return r.placeStruct(t)
	default:
		if r.ints >= arm64IntRegs && t.Size() < 8 {
			return errNarrowSpill
		}

		r.ints++
	}

	return nil
}

// placeStruct takes the registers of a struct argument: float registers
// for a homogeneous floating-point aggregate, integer ones (or the stack)
// for any other.
func (r *arm64Regs) placeStruct(t reflect.Type) error {
	if n := hfaMembers(t); n > 0 {
		if r.floats < arm64FloatRegs && r.floats+n > arm64FloatRegs {
			return fmt.Errorf("starts at float register %d and does not fit, which purego splits on arm64", r.floats)
		}

		r.floats = min(r.floats+n, arm64FloatRegs)

		return nil
	}

	words := 1 // larger than 16 bytes: passed by reference
	if t.Size() <= 16 {
		words = int(t.Size()+7) / 8
	}

	if r.ints+words > arm64IntRegs {
		r.ints = arm64IntRegs // the whole struct goes on the stack
	} else {
		r.ints += words
	}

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
