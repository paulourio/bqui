//go:build darwin

package objc

import (
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

// These tests pin the observable semantics of the bridge primitives, so the
// cheaper call paths keep behaving exactly like the purego ones they replace.

func TestStringConversionSemantics(t *testing.T) {
	WithPool(func() {
		// stringWithUTF8String: reads a C string, so an embedded NUL ends it.
		if got := GoString(String("a\x00b")); got != "a" {
			t.Errorf("embedded NUL: got %q, want %q", got, "a")
		}

		// A trailing NUL is the terminator itself, not part of the text.
		if got := GoString(String("abc\x00")); got != "abc" {
			t.Errorf("trailing NUL: got %q, want %q", got, "abc")
		}

		// Invalid UTF-8 shows as U+FFFD, one per byte (TestStringInvalidUTF8).
		if got := GoString(String("\xff")); got != "�" {
			t.Errorf("invalid UTF-8: got %q, want U+FFFD", got)
		}

		if s := String(""); s == Nil || GoString(s) != "" {
			t.Errorf("empty string: got %#x %q, want a non-nil empty NSString", s, GoString(s))
		}

		big := strings.Repeat("0123456789abcdef☃", 100<<10/19)
		if got := GoString(String(big)); got != big {
			t.Errorf("100 KiB round trip: got %d bytes, want %d", len(got), len(big))
		}

		// Either side of the pooled C-string buffer: the last length that
		// fits with its NUL, the first that does not, and a stale longer
		// string left in the buffer by the previous call.
		for _, n := range []int{cstrPoolBufSize - 1, cstrPoolBufSize, 1, cstrPoolBufSize - 1, 0} {
			s := strings.Repeat("é", n/2) + strings.Repeat("x", n%2)
			if got := GoString(String(s)); got != s {
				t.Errorf("%d-byte round trip: got %d bytes", n, len(got))
			}
		}

		if got := GoString(String(strings.Repeat("y", cstrPoolBufSize-3) + "\x00z")); len(got) != cstrPoolBufSize-3 {
			t.Errorf("pooled embedded NUL: got %d bytes, want %d", len(got), cstrPoolBufSize-3)
		}

		if got := GoString(Nil); got != "" {
			t.Errorf("GoString(nil) = %q", got)
		}
	})
}

func TestGoStringStopsAtEmbeddedNUL(t *testing.T) {
	WithPool(func() {
		const utf8Encoding = 4

		b := []byte("a\x00b")
		s := Msg(Msg(Cls("NSString"), "alloc"), "initWithBytes:length:encoding:",
			unsafe.Pointer(&b[0]), uint64(len(b)), uint64(utf8Encoding))
		defer Release(s)

		if n := Send[uint64](s, "length"); n != 3 {
			t.Fatalf("length = %d, want 3", n)
		}

		if got := GoString(s); got != "a" {
			t.Errorf("GoString = %q, want %q", got, "a")
		}
	})
}

type myInt int64

func TestFoundationIntegerReturns(t *testing.T) {
	WithPool(func() {
		num := func(sel string, v any) ID { return Msg(Cls("NSNumber"), sel, v) }

		if got := Send[int32](num("numberWithInt:", int32(-7)), "intValue"); got != -7 {
			t.Errorf("intValue = %d", got)
		}

		if got := Send[int16](num("numberWithShort:", int16(-300)), "shortValue"); got != -300 {
			t.Errorf("shortValue = %d", got)
		}

		if got := Send[int8](num("numberWithChar:", int8(-5)), "charValue"); got != -5 {
			t.Errorf("charValue = %d", got)
		}

		if got := Send[uint16](num("numberWithUnsignedShort:", uint16(65000)), "unsignedShortValue"); got != 65000 {
			t.Errorf("unsignedShortValue = %d", got)
		}

		if got := Send[uint8](num("numberWithUnsignedChar:", uint8(250)), "unsignedCharValue"); got != 250 {
			t.Errorf("unsignedCharValue = %d", got)
		}

		if !Send[bool](num("numberWithBool:", true), "boolValue") {
			t.Error("boolValue(true) = false")
		}

		if Send[bool](num("numberWithBool:", false), "boolValue") {
			t.Error("boolValue(false) = true")
		}

		if got := Send[float32](num("numberWithFloat:", float32(-2.5)), "floatValue"); got != -2.5 {
			t.Errorf("floatValue = %v", got)
		}

		if got := Send[myInt](num("numberWithLongLong:", int64(-1<<40)), "longLongValue"); got != -1<<40 {
			t.Errorf("named longLongValue = %d", got)
		}

		if got := Send[int](num("numberWithInteger:", -123456789), "integerValue"); got != -123456789 {
			t.Errorf("integerValue = %d", got)
		}
	})
}

// signedClass implements methods that echo their arguments, to check sign
// and zero extension of narrow integers and argument order in both paths.
var signedClass = LazyClass("BQUITestSignedArgs", "NSObject", nil, func() []Method {
	return []Method{
		{Sel: "combine:b:c:d:", Fn: func(_ ID, _ SEL, a int32, b int8, c bool, d uint16) int64 {
			v := int64(a)*1_000_000 + int64(b)*1_000 + int64(d)
			if c {
				v = -v
			}

			return v
		}},
		{Sel: "narrow:", Fn: func(_ ID, _ SEL, a int64) int32 { return int32(a) }},
		{Sel: "four:b:c:d:", Fn: func(_ ID, _ SEL, a, b, c, d ID) ID { return a ^ b<<1 ^ c<<2 ^ d<<3 }},
		{Sel: "five:b:c:d:e:", Fn: func(_ ID, _ SEL, a, b, c, d, e ID) ID {
			return a ^ b<<1 ^ c<<2 ^ d<<3 ^ e<<4
		}},
	}
})

func TestGoClassIntegerArguments(t *testing.T) {
	WithPool(func() {
		obj := Msg(Msg(signedClass(), "alloc"), "init")
		defer Release(obj)

		want := -(int64(-70000)*1_000_000 + int64(-3)*1_000 + 65535)
		if got := Send[int64](obj, "combine:b:c:d:", int32(-70000), int8(-3), true, uint16(65535)); got != want {
			t.Errorf("combine (true) = %d, want %d", got, want)
		}

		want = int64(12)*1_000_000 + int64(127)*1_000 + 1
		if got := Send[int64](obj, "combine:b:c:d:", int32(12), int8(127), false, uint16(1)); got != want {
			t.Errorf("combine (false) = %d, want %d", got, want)
		}

		if got := Send[int32](obj, "narrow:", int64(-5)); got != -5 {
			t.Errorf("narrow = %d, want -5", got)
		}

		a, b, c, d, e := ID(0x1000), ID(0x20000), ID(0x300000), ID(0x4000000), ID(0x50000000)
		if got := Msg(obj, "four:b:c:d:", a, b, c, d); got != a^b<<1^c<<2^d<<3 {
			t.Errorf("four = %#x", got)
		}

		if got := Msg(obj, "five:b:c:d:e:", a, b, c, d, e); got != a^b<<1^c<<2^d<<3^e<<4 {
			t.Errorf("five = %#x", got)
		}
	})
}

func TestClsSeesLateRegistration(t *testing.T) {
	const name = "BQUITestLateClass"

	if got := Cls(name); got != Nil {
		t.Fatalf("Cls(%q) before registration = %#x, want nil", name, got)
	}

	cls, err := RegisterClass(name, "NSObject", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := Cls(name); got != ID(cls) {
		t.Fatalf("Cls(%q) after registration = %#x, want %#x", name, got, cls)
	}

	first, second := Cls("NSString"), Cls("NSString")
	if first == Nil || first != second {
		t.Errorf("Cls(NSString) not stable: %#x, %#x", first, second)
	}
}

func retainCount(id ID) uint64 { return Send[uint64](id, "retainCount") }

func TestWithPoolDrainsAutoreleased(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	obj := New("NSObject")
	defer Release(obj)

	Retain(obj)
	WithPool(func() {
		Msg(obj, "autorelease")

		if got := retainCount(obj); got != 2 {
			t.Errorf("inside pool retainCount = %d, want 2", got)
		}
	})

	if got := retainCount(obj); got != 1 {
		t.Errorf("after pool retainCount = %d, want 1", got)
	}
}

func TestWithPoolNested(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	obj := New("NSObject")
	defer Release(obj)

	Retain(obj)
	Retain(obj)
	WithPool(func() {
		Msg(obj, "autorelease")
		WithPool(func() {
			Msg(obj, "autorelease")
		})

		if got := retainCount(obj); got != 2 {
			t.Errorf("after inner pool retainCount = %d, want 2", got)
		}
	})

	if got := retainCount(obj); got != 1 {
		t.Errorf("after outer pool retainCount = %d, want 1", got)
	}
}

func TestWithPoolDrainsOnPanic(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	obj := New("NSObject")
	defer Release(obj)

	Retain(obj)

	func() {
		defer func() {
			if r := recover(); r != "boom" {
				t.Errorf("recovered %v, want boom", r)
			}
		}()

		WithPool(func() {
			Msg(obj, "autorelease")
			panic("boom")
		})
	}()

	if got := retainCount(obj); got != 1 {
		t.Errorf("after panicking pool retainCount = %d, want 1", got)
	}
}

// allocBound fails when fn allocates more than max times per call.
func allocBound(t *testing.T, name string, limit float64, fn func()) {
	t.Helper()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	fn() // warm caches

	if got := testing.AllocsPerRun(200, fn); got > limit {
		t.Errorf("%s: %v allocs per call, want <= %v", name, got, limit)
	}
}

func TestBridgeAllocationBounds(t *testing.T) {
	skipInSafeMode(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	allocBound(t, "Cls", 0, func() { _ = Cls("NSString") })

	WithPool(func() {
		n := Msg(Cls("NSNumber"), "numberWithDouble:", 1.5)

		allocBound(t, "Send[float64]", 0, func() { _ = Send[float64](n, "doubleValue") })

		sz := Msg(Cls("NSValue"), "valueWithSize:", Size{Width: 3, Height: 4})
		allocBound(t, "Send[Size]", 0, func() { _ = Send[Size](sz, "sizeValue") })

		if runtime.GOARCH == "arm64" { // amd64 returns a Rect in memory, through purego
			rc := Msg(Cls("NSValue"), "valueWithRect:", Rect{Size: Size{Width: 3, Height: 4}})
			allocBound(t, "Send[Rect]", 0, func() { _ = Send[Rect](rc, "rectValue") })
		}

		s := String("not a tagged pointer, long enough")
		allocBound(t, "Msg", 0, func() { _ = Msg(s, "self") })
		allocBound(t, "Send[uint64]", 0, func() { _ = Send[uint64](s, "length") })
		allocBound(t, "GoString", 1, func() { _ = GoString(s) })
		allocBound(t, "String", 0, func() { _ = String("2024-01-02 03:04:05.123456 UTC") })
		allocBound(t, "WithPool", 0, func() { WithPool(func() {}) })

		ms := Msg(Msg(Cls("NSMutableString"), "alloc"), "initWithString:", s)
		defer Release(ms)

		// A Go method as the target would add its callback's allocations.
		appendSel := ID(Sel("stringByAppendingString:"))

		allocBound(t, "MsgIDs(0)", 0, func() { _ = MsgIDs(s, "self") })
		allocBound(t, "MsgIDs(1)", 0, func() { _ = MsgIDs(s, "isEqual:", s) })
		allocBound(t, "MsgIDs(3)", 0, func() {
			_ = MsgIDs(s, "performSelector:withObject:withObject:", appendSel, s, s)
		})
		allocBound(t, "Number", 0, func() { _ = Number(1 << 40) })
		allocBound(t, "RespondsTo", 0, func() { _ = RespondsTo(s, "length") })

		arr := Array(s, s, s)
		allocBound(t, "ArrayItems(3)", 1, func() { _ = ArrayItems(arr) })

		allocBound(t, "Msg(Range)", 1, func() { _ = Msg(ms, "substringWithRange:", Range{Location: 1, Length: 3}) })
	})
}

// TestPackInts runs in safe mode too: there the valve's NSRange check must
// send every argument list holding a Range to purego instead.
func TestPackInts(t *testing.T) {
	type named int64

	var a [maxFastArgs]uintptr

	// Signed values are sign-extended to the full register and unsigned
	// ones zero-extended. The callee may read 32 bits of a narrow argument
	// (arm64 leaves that extension to the caller), so a zero-extended
	// negative would arrive as a large positive number.
	for _, c := range []struct {
		args []any
		want [maxFastArgs]uintptr
	}{
		{[]any{int8(-1), uint16(0xffff), true, ID(7)}, [maxFastArgs]uintptr{^uintptr(0), 0xffff, 1, 7}},
		{[]any{int16(-2), int32(-3), int(-4), int64(-5)}, [maxFastArgs]uintptr{^uintptr(1), ^uintptr(2), ^uintptr(3), ^uintptr(4)}},
		{[]any{uint8(0xff), uint32(0xffff_ffff), false, uint64(1 << 63)}, [maxFastArgs]uintptr{0xff, 0xffff_ffff, 0, 1 << 63}},
		{[]any{SEL(8), Class(9), Word(10), uint(11)}, [maxFastArgs]uintptr{8, 9, 10, 11}},
		{[]any{ID(1), Range{Location: 2, Length: 3}, ID(4)}, [maxFastArgs]uintptr{1, 2, 3, 4}},
		{[]any{Range{Location: 1 << 63, Length: ^uint64(0)}, Range{Location: 5, Length: 6}}, [maxFastArgs]uintptr{1 << 63, ^uintptr(0), 5, 6}},
	} {
		a = [maxFastArgs]uintptr{}

		if safeSend && hasRange(c.args) {
			if packInts(c.args, &a) {
				t.Errorf("packInts(%v) packed a Range with BQUI_OBJC_SAFE=1", c.args)
			}

			continue
		}

		if !packInts(c.args, &a) {
			t.Fatalf("packInts(%v) rejected integer arguments", c.args)
		}

		if a != c.want {
			t.Errorf("packInts(%v) = %#x, want %#x", c.args, a, c.want)
		}
	}

	for _, args := range [][]any{
		{1.5},
		{float32(1)},
		{"s"},
		{unsafe.Pointer(&a)},
		{uintptr(10)},
		{named(1)},
		{rect{}},
		{ID(1), ID(2), ID(3), ID(4), ID(5)},
		{ID(1), ID(2), ID(3), Range{}},
		{Range{}, Range{}, ID(1)},
		{&Range{}},
	} {
		if packInts(args, &a) {
			t.Errorf("packInts(%T...) accepted, want the purego path", args[0])
		}
	}
}

func hasRange(args []any) bool {
	for _, a := range args {
		if _, ok := a.(Range); ok {
			return true
		}
	}

	return false
}

// TestWithPoolUnlockedGoroutine runs pools on goroutines that are not locked
// to a thread and yield inside the pool; WithPool must keep them on the
// pushing thread, or the pop would hit another thread's pool stack.
func TestWithPoolUnlockedGoroutine(t *testing.T) {
	obj := New("NSObject")
	defer Release(obj)

	const n = 8

	done := make(chan struct{})

	for range n {
		Retain(obj)

		go func() {
			defer func() { done <- struct{}{} }()

			WithPool(func() {
				Msg(obj, "autorelease")

				for range 50 {
					runtime.Gosched()
				}
			})
		}()
	}

	for range n {
		<-done
	}

	if got := retainCount(obj); got != 1 {
		t.Errorf("after pools retainCount = %d, want 1", got)
	}
}

// TestFromReg pins how integer results are read from the result register:
// only the low sizeof(T) bytes count, since the callee leaves the rest
// undefined, and BOOL is its low byte (as purego reads it).
func TestFromReg(t *testing.T) {
	if fromReg[bool](0x100, resultMode[bool]()) {
		t.Error("bool from 0x100 = true, want false: only the low byte is BOOL")
	}

	if !fromReg[bool](0xffff_ff02, resultMode[bool]()) {
		t.Error("bool from 0xffffff02 = false, want true")
	}

	if got := fromReg[int8](0xdead_beef_ffff_ff85, resultMode[int8]()); got != -123 {
		t.Errorf("int8 = %d, want -123", got)
	}

	if got := fromReg[uint16](0x1234_5678, resultMode[uint16]()); got != 0x5678 {
		t.Errorf("uint16 = %#x, want 0x5678", got)
	}

	if got := fromReg[int32](0x7_ffff_fffb, resultMode[int32]()); got != -5 {
		t.Errorf("int32 = %d, want -5", got)
	}

	if got := fromReg[myInt](^uintptr(0), resultMode[myInt]()); got != -1 {
		t.Errorf("named int64 = %d, want -1", got)
	}
}
