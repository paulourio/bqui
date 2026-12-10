//go:build darwin

package objc

import (
	"fmt"
	"strings"
	"testing"
)

// TestSendSuperOfUnderSubclass mimics KVO's isa-swizzling: the instance's
// dynamic class is a subclass of the class whose override calls super.
// SendSuper would look up the superclass of the dynamic class (the
// override's own class) and recurse; SendSuperOf names NSObject.
func TestSendSuperOfUnderSubclass(t *testing.T) {
	calls := 0
	base := LazyClass("BQUITestSuperBase", "NSObject", nil, func() []Method {
		return []Method{{Sel: "description", Fn: func(self ID, cmd SEL) ID {
			calls++
			if calls > 1 {
				return String("recursed")
			}

			return String("base:" + GoString(SendSuperOf[ID](self, Cls("NSObject"), cmd)))
		}}}
	})
	base()

	sub := LazyClass("BQUITestSuperSub", "BQUITestSuperBase", nil, func() []Method { return nil })

	WithPool(func() {
		obj := Msg(Msg(sub(), "alloc"), "init")
		defer Release(obj)

		got := GoString(Msg(obj, "description"))
		if calls != 1 || !strings.HasPrefix(got, "base:<BQUITestSuperSub") {
			t.Fatalf("description = %q after %d calls, want one call prefixed base:<BQUITestSuperSub", got, calls)
		}

		if ok := SendSuperOf[bool](obj, Cls("NSObject"), Sel("isKindOfClass:"), Cls("NSObject")); !ok {
			t.Fatal("SendSuperOf[bool] isKindOfClass: NSObject = false")
		}
	})
}

// TestSendSuperOfFastPathAllocs checks that a super call with an integer
// result and no argument, or SendSuperIDs with object arguments, allocates
// nothing (AppKit calls the grid row overrides for every row it prepares)
// and still returns the superclass's answer.
func TestSendSuperOfFastPathAllocs(t *testing.T) {
	skipInSafeMode(t)

	WithPool(func() {
		s := String("not a tagged pointer, long enough")
		want := uint64(s) // -[NSObject hash] is the object's address

		if got := SendSuperOf[uint64](s, Cls("NSObject"), Sel("hash")); got != want {
			t.Errorf("SendSuperOf[uint64] hash = %#x, want %#x", got, want)
		}

		if !SendSuperOf[bool](s, Cls("NSObject"), Sel("isEqual:"), s) {
			t.Error("SendSuperOf[bool] isEqual: self = false")
		}

		allocBound(t, "SendSuperOf(0)", 0, func() { _ = SendSuperOf[uint64](s, Cls("NSObject"), Sel("hash")) })
		allocBound(t, "SendSuperIDs(1)", 0, func() { _ = SendSuperIDs(s, Cls("NSObject"), Sel("isEqual:"), s) })

		if SendSuperIDs(s, Cls("NSObject"), Sel("isEqual:"), s) == Nil {
			t.Error("SendSuperIDs isEqual: self = NO")
		}
	})
}

var (
	nativeTestClass = LazyClass("BQUITestNative", "NSObject", nil, func() []Method {
		return []Method{
			{Sel: "bquiNo", Fn: Native{Class: "NSObject", Sel: "isProxy"}},
			{Sel: "bquiYes", Fn: Native{Class: "NSObject", Sel: "allowsWeakReference"}},
		}
	})
	nativeMissing int // classes registered by TestNativeMethods (-test.count)
)

// TestNativeMethods registers methods that reuse NSObject's isProxy (NO)
// and allowsWeakReference (YES), and a Native naming a missing method,
// which registration refuses.
func TestNativeMethods(t *testing.T) {
	WithPool(func() {
		obj := Msg(Msg(nativeTestClass(), "alloc"), "init")
		defer Release(obj)

		if Send[bool](obj, "bquiNo") {
			t.Error("bquiNo (isProxy) = YES")
		}

		if !Send[bool](obj, "bquiYes") {
			t.Error("bquiYes (allowsWeakReference) = NO")
		}
	})

	nativeMissing++

	_, err := RegisterClass(fmt.Sprintf("BQUITestNativeMissing%d", nativeMissing), "NSObject", nil,
		[]Method{{Sel: "bquiNone", Fn: Native{Class: "NSObject", Sel: "bquiNoSuchMethod"}}})
	if err == nil || !strings.Contains(err.Error(), "has no method bquiNoSuchMethod") {
		t.Errorf("Native naming a missing method: err = %v", err)
	}
}
