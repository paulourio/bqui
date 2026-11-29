//go:build darwin

package objc

import (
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
