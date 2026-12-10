//go:build darwin

package objc

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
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

// TestSendSuperOfFastPathAllocs checks that super calls return the
// superclass's answer and, outside safe mode, that one with an integer
// result and no argument, or SendSuperIDs with object arguments,
// allocates nothing (AppKit calls the grid row overrides for every row it
// prepares).
func TestSendSuperOfFastPathAllocs(t *testing.T) {
	WithPool(func() {
		s := String("not a tagged pointer, long enough")
		want := uint64(s) // -[NSObject hash] is the object's address

		if got := SendSuperOf[uint64](s, Cls("NSObject"), Sel("hash")); got != want {
			t.Errorf("SendSuperOf[uint64] hash = %#x, want %#x", got, want)
		}

		if !SendSuperOf[bool](s, Cls("NSObject"), Sel("isEqual:"), s) {
			t.Error("SendSuperOf[bool] isEqual: self = false")
		}

		if SendSuperIDs(s, Cls("NSObject"), Sel("isEqual:"), s) == Nil {
			t.Error("SendSuperIDs isEqual: self = NO")
		}

		if SafeMode() {
			return // the bridge's fast paths are off: no allocation bound
		}

		allocBound(t, "SendSuperOf(0)", 0, func() { _ = SendSuperOf[uint64](s, Cls("NSObject"), Sel("hash")) })
		allocBound(t, "SendSuperIDs(1)", 0, func() { _ = SendSuperIDs(s, Cls("NSObject"), Sel("isEqual:"), s) })
	})
}

// growStack recurses with large frames, so the goroutine's stack grows
// and is copied.
func growStack(n int) int {
	var pad [512]byte

	pad[n%len(pad)] = byte(n)
	if n == 0 {
		return int(pad[0])
	}

	return growStack(n-1) + int(pad[n%len(pad)])
}

// nestedSuperClass's debugDescription calls NSObject's, which sends
// description to self: a second Go override, whose own super call runs
// while the first one's pooled objc_super is in use, after growing the
// stack and collecting garbage.
var nestedSuperClass = LazyClass("BQUITestNestedSuper", "NSObject", nil, func() []Method {
	return []Method{
		{Sel: "debugDescription", Fn: func(self ID, cmd SEL) ID {
			return String("outer:" + GoString(SendSuperOf[ID](self, Cls("NSObject"), cmd)))
		}},
		{Sel: "description", Fn: func(self ID, cmd SEL) ID {
			growStack(2000)
			runtime.GC()

			r := SendSuperOf[ID](self, Cls("NSObject"), cmd)

			runtime.GC()

			return String("inner:" + GoString(r))
		}},
	}
})

// TestSendSuperNestedConcurrent re-enters super calls from 8 goroutines at
// once, 200 times each.
func TestSendSuperNestedConcurrent(t *testing.T) {
	nestedSuperClass()

	var wg sync.WaitGroup

	errs := make(chan string, 8)

	for g := range 8 {
		wg.Go(func() {
			WithPool(func() {
				obj := Msg(Msg(nestedSuperClass(), "alloc"), "init")
				defer Release(obj)

				for i := range 200 {
					if got := GoString(Msg(obj, "debugDescription")); !strings.HasPrefix(got, "outer:inner:<BQUITestNestedSuper") {
						errs <- fmt.Sprintf("goroutine %d call %d: %q", g, i, got)

						return
					}
				}
			})
		})
	}

	wg.Wait()
	close(errs)

	for e := range errs {
		t.Error(e)
	}
}

var (
	nativeTestClass = LazyClass("BQUITestNative", "NSObject", nil, func() []Method {
		return []Method{
			{Sel: "bquiNo", Fn: Native{Class: "NSObject", Sel: "isProxy"}},
			{Sel: "bquiYes", Fn: Native{Class: "NSObject", Sel: "allowsWeakReference"}},
			// An inherited BOOL getter of the same signature.
			{Sel: "allowsWeakReference", Fn: Native{Class: "NSObject", Sel: "isProxy"}},
		}
	})
	nativeRuns int // TestNativeMethods runs (-test.count), for unique class names
)

// TestNativeMethods registers methods that reuse NSObject's isProxy (NO)
// and allowsWeakReference (YES), and checks that registration refuses a
// bad Native without leaving a class behind.
func TestNativeMethods(t *testing.T) {
	if err := Load(); err != nil {
		t.Fatal(err)
	}

	WithPool(func() {
		obj := Msg(Msg(nativeTestClass(), "alloc"), "init")
		defer Release(obj)

		if Send[bool](obj, "bquiNo") {
			t.Error("bquiNo (isProxy) = YES")
		}

		if !Send[bool](obj, "bquiYes") {
			t.Error("bquiYes (allowsWeakReference) = NO")
		}

		if Send[bool](obj, "allowsWeakReference") {
			t.Error("allowsWeakReference (isProxy) = YES")
		}
	})

	nativeRuns++

	isProxy := Native{Class: "NSObject", Sel: "isProxy"}

	for i, c := range []struct {
		name, super string
		methods     []Method
		want        string
	}{
		{"missing method", "NSObject", []Method{{Sel: "bquiNone", Fn: Native{Class: "NSObject", Sel: "bquiNoSuchMethod"}}}, "has no method bquiNoSuchMethod"},
		{"missing class", "NSObject", []Method{{Sel: "bquiNone", Fn: Native{Class: "BQUINoSuchClass", Sel: "isProxy"}}}, "no class BQUINoSuchClass"},
		{"Go and native", "NSObject", []Method{
			{Sel: "bquiTwice", Fn: func(ID, SEL) bool { return true }},
			{Sel: "bquiTwice", Fn: isProxy},
		}, "both a Go and a native method"},
		{"CGFloat result", "NSView", []Method{{Sel: "alphaValue", Fn: isProxy}}, "the inherited method"},
		{"arguments", "NSObject", []Method{{Sel: "isEqual:", Fn: isProxy}}, "the inherited method"},
	} {
		name := fmt.Sprintf("BQUITestNativeBad%d_%d", nativeRuns, i)

		_, err := RegisterClass(name, c.super, nil, c.methods)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}

		// The refusal came before the class existed: the name is free.
		if _, err := RegisterClass(name, "NSObject", nil, nil); err != nil {
			t.Errorf("%s: the refused class's name is taken: %v", c.name, err)
		}
	}
}
