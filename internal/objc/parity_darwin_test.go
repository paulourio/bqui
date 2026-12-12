//go:build darwin

package objc

import (
	"math"
	"runtime"
	"testing"
)

// These tests compare the fast call paths with purego's generic ones on the
// same objects, and pin what the paths that stay generic cost, so a change
// to either side shows up as a difference rather than as a crash later.

// msgGeneric sends sel through purego's reflective ID.Send, bypassing the
// fast paths.
func msgGeneric(id ID, sel string, args ...any) ID { return id.Send(Sel(sel), args...) }

// sendGeneric sends sel through the registered purego wrapper for T,
// bypassing the fast paths.
func sendGeneric[T any](id ID, sel string, args ...any) T {
	return sendFunc[T]()(id, Sel(sel), args...)
}

func TestIntegerFastPathParity(t *testing.T) {
	WithPool(func() {
		for _, v := range []uint64{0, 1, 1<<55 - 1, 1 << 55, 1 << 63, math.MaxUint64} {
			n := msgGeneric(Cls("NSNumber"), "numberWithUnsignedLongLong:", v)
			fast, slow := Send[uint64](n, "unsignedLongLongValue"), sendGeneric[uint64](n, "unsignedLongLongValue")

			if fast != v || slow != v {
				t.Errorf("unsignedLongLongValue(%d): fast %d, generic %d", v, fast, slow)
			}

			if m := Msg(Cls("NSNumber"), "numberWithUnsignedLongLong:", v); sendGeneric[uint64](m, "unsignedLongLongValue") != v {
				t.Errorf("numberWithUnsignedLongLong:(%d) on the fast path", v)
			}
		}

		for _, v := range []int64{math.MinInt64, -1, 0, math.MaxInt64} {
			n := Msg(Cls("NSNumber"), "numberWithLongLong:", v)
			fast, slow := Send[int64](n, "longLongValue"), sendGeneric[int64](n, "longLongValue")

			if fast != v || slow != v {
				t.Errorf("longLongValue(%d): fast %d, generic %d", v, fast, slow)
			}
		}
	})
}

type myFloat float64

// floatCases holds the doubles whose bits must survive the float result
// path, signed zeros, infinities and NaN payloads included.
var floatCases = []float64{
	0, math.Copysign(0, -1), 1, -1, math.Pi, math.MaxFloat64, math.SmallestNonzeroFloat64,
	math.Inf(1), math.Inf(-1), math.NaN(), math.Float64frombits(0x7ff80000deadbeef),
}

func TestFloatResultParity(t *testing.T) {
	WithPool(func() {
		for _, v := range floatCases {
			n := msgGeneric(Cls("NSNumber"), "numberWithDouble:", v)
			fast, slow := Send[float64](n, "doubleValue"), sendGeneric[float64](n, "doubleValue")

			// NSNumber may quiet or drop a NaN payload; both paths must
			// still read the same bits.
			if math.Float64bits(fast) != math.Float64bits(slow) {
				t.Errorf("doubleValue(%v): fast %#x, generic %#x", v, math.Float64bits(fast), math.Float64bits(slow))
			}

			if !math.IsNaN(v) && math.Float64bits(fast) != math.Float64bits(v) {
				t.Errorf("doubleValue(%v) = %v", v, fast)
			}

			if got := Send[myFloat](n, "doubleValue"); math.Float64bits(float64(got)) != math.Float64bits(slow) {
				t.Errorf("named doubleValue(%v) = %v", v, got)
			}
		}

		if got := Send[float32](Msg(Cls("NSNumber"), "numberWithFloat:", float32(-2.5)), "floatValue"); got != -2.5 {
			t.Errorf("float32 floatValue = %v", got)
		}
	})
}

func TestSizeAndPointResultParity(t *testing.T) {
	same := func(a, b float64) bool { return math.Float64bits(a) == math.Float64bits(b) }

	WithPool(func() {
		for i := range floatCases {
			w, h := floatCases[i], floatCases[len(floatCases)-1-i]

			vs := msgGeneric(Cls("NSValue"), "valueWithSize:", Size{Width: w, Height: h})
			fs, gs := Send[Size](vs, "sizeValue"), sendGeneric[Size](vs, "sizeValue")

			if !same(fs.Width, gs.Width) || !same(fs.Height, gs.Height) {
				t.Errorf("sizeValue(%v, %v): fast %+v, generic %+v", w, h, fs, gs)
			}

			if !math.IsNaN(w) && !math.IsNaN(h) && (!same(fs.Width, w) || !same(fs.Height, h)) {
				t.Errorf("sizeValue(%v, %v) = %+v", w, h, fs)
			}

			vp := msgGeneric(Cls("NSValue"), "valueWithPoint:", Point{X: h, Y: w})
			fp, gp := Send[Point](vp, "pointValue"), sendGeneric[Point](vp, "pointValue")

			if !same(fp.X, gp.X) || !same(fp.Y, gp.Y) {
				t.Errorf("pointValue(%v, %v): fast %+v, generic %+v", h, w, fp, gp)
			}
		}

		// A nil receiver right after a non-zero result must not see the
		// previous registers or frame contents.
		vs := Msg(Cls("NSValue"), "valueWithSize:", Size{Width: 7, Height: 8})
		if got := Send[Size](vs, "sizeValue"); got != (Size{Width: 7, Height: 8}) {
			t.Fatalf("sizeValue = %+v", got)
		}

		if got := Send[Size](Nil, "sizeValue"); got != (Size{}) {
			t.Errorf("Send[Size](nil) after a result = %+v", got)
		}

		if got := Send[Point](Nil, "pointValue"); got != (Point{}) {
			t.Errorf("Send[Point](nil) = %+v", got)
		}

		if got := Send[float64](Nil, "doubleValue"); math.Float64bits(got) != 0 {
			t.Errorf("Send[float64](nil) = %v", got)
		}

		if got := sendGeneric[Size](Nil, "sizeValue"); got != (Size{}) {
			t.Errorf("generic Send[Size](nil) = %+v", got)
		}
	})
}

// TestRectResultParity: a Rect result (d0-d3 on arm64, purego's stret path
// on amd64) carries the bits the generic path returns, and a nil receiver
// right after a non-zero rect returns a zero one.
func TestRectResultParity(t *testing.T) {
	same := func(a, b float64) bool { return math.Float64bits(a) == math.Float64bits(b) }

	WithPool(func() {
		n := len(floatCases)
		for i := range floatCases {
			r := Rect{
				Origin: Point{X: floatCases[i], Y: floatCases[(i+1)%n]},
				Size:   Size{Width: floatCases[(i+2)%n], Height: floatCases[(i+3)%n]},
			}

			v := msgGeneric(Cls("NSValue"), "valueWithRect:", r)
			f, g := Send[Rect](v, "rectValue"), sendGeneric[Rect](v, "rectValue")

			if !same(f.Origin.X, g.Origin.X) || !same(f.Origin.Y, g.Origin.Y) ||
				!same(f.Size.Width, g.Size.Width) || !same(f.Size.Height, g.Size.Height) {
				t.Errorf("rectValue(%+v): fast %+v, generic %+v", r, f, g)
			}
		}

		want := Rect{Origin: Point{X: 1, Y: 2}, Size: Size{Width: 3, Height: 4}}

		v := Msg(Cls("NSValue"), "valueWithRect:", want)
		if got := Send[Rect](v, "rectValue"); got != want {
			t.Fatalf("rectValue = %+v", got)
		}

		if got := Send[Rect](Nil, "rectValue"); got != (Rect{}) {
			t.Errorf("Send[Rect](nil) after a result = %+v", got)
		}
	})
}

func TestNilReceiverParity(t *testing.T) {
	WithPool(func() {
		if got := Send[uint64](Nil, "length"); got != 0 {
			t.Errorf("Send[uint64](nil) = %d", got)
		}

		if Send[bool](Nil, "boolValue") {
			t.Error("Send[bool](nil) = true")
		}

		if got := Msg(Nil, "self"); got != Nil {
			t.Errorf("Msg(nil) = %#x", got)
		}

		if got := sendGeneric[uint64](Nil, "length"); got != 0 {
			t.Errorf("generic Send[uint64](nil) = %d", got)
		}
	})
}

func TestRangeArgumentParity(t *testing.T) {
	const nsNotFound = 1<<63 - 1

	WithPool(func() {
		for _, r := range []Range{{}, {Location: nsNotFound}, {Location: 1 << 63, Length: math.MaxUint64}, {Location: 5, Length: 7}} {
			v := Msg(Cls("NSValue"), "valueWithRange:", r)
			if got := sendGeneric[Range](v, "rangeValue"); got != r {
				t.Errorf("valueWithRange:(%+v) read back %+v", r, got)
			}

			if !Send[bool](v, "isEqualToValue:", msgGeneric(Cls("NSValue"), "valueWithRange:", r)) {
				t.Errorf("valueWithRange:(%+v) differs from the generic path", r)
			}
		}

		set := Msg(Cls("NSIndexSet"), "indexSetWithIndexesInRange:", Range{Location: 10, Length: 5})
		if n, first := Send[uint64](set, "count"), Send[uint64](set, "firstIndex"); n != 5 || first != 10 {
			t.Errorf("indexSetWithIndexesInRange:{10,5}: count %d, firstIndex %d", n, first)
		}

		s := String("0123456789")
		if got := GoString(Msg(s, "substringWithRange:", Range{Location: 2, Length: 3})); got != "234" {
			t.Errorf("substringWithRange:{2,3} = %q", got)
		}
	})
}

func TestMsgIDsMatchesMsg(t *testing.T) {
	WithPool(func() {
		obj := Msg(Msg(signedClass(), "alloc"), "init")
		defer Release(obj)

		a, b, c, d, e := ID(0x1000), ID(0x20000), ID(0x300000), ID(0x4000000), ID(0x50000000)

		if got, want := MsgIDs(obj, "four:b:c:d:", a, b, c, d), msgGeneric(obj, "four:b:c:d:", a, b, c, d); got != want {
			t.Errorf("four: MsgIDs %#x, generic %#x", got, want)
		}

		if got, want := MsgIDs(obj, "five:b:c:d:e:", a, b, c, d, e), Msg(obj, "five:b:c:d:e:", a, b, c, d, e); got != want {
			t.Errorf("five (fallback): MsgIDs %#x, Msg %#x", got, want)
		}

		if got := MsgIDs(obj, "self"); got != obj {
			t.Errorf("self = %#x, want %#x", got, obj)
		}

		s := String("abc")
		if MsgIDs(s, "isEqual:", String("abc")) == Nil || MsgIDs(s, "isEqual:", String("abd")) != Nil {
			t.Error("isEqual: mismatch")
		}

		if got := MsgIDs(Nil, "isEqual:", s); got != Nil {
			t.Errorf("MsgIDs(nil) = %#x", got)
		}

		if got := Uint64(Number(1 << 40)); got != 1<<40 {
			t.Errorf("Number(1<<40) = %d", got)
		}

		if !RespondsTo(s, "length") || RespondsTo(s, "bogusSelector:") || RespondsTo(Nil, "length") {
			t.Error("RespondsTo mismatch")
		}
	})
}

// callbackClass implements the two delegate shapes bqui uses most: a void
// notification and a table view-for-row style lookup.
var callbackClass = LazyClass("BQUITestCallbackCost", "NSObject", nil, func() []Method {
	return []Method{
		{Sel: "ping", Fn: func(_ ID, _ SEL) {}},
		{Sel: "view:column:row:", Fn: func(_ ID, _ SEL, a, b ID, row int64) ID { return a ^ b ^ ID(row) }},
	}
})

// Callback allocation costs per delegate call, through purego's reflective
// callback trampoline, on top of the cost of the send that triggers them.
// Own callback trampolines would remove them (deferred); the bounds keep
// them from growing.
const (
	callbackVoidAllocs = 1
	callbackViewAllocs = 3
)

func TestCallbackAllocs(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	WithPool(func() {
		obj := Msg(Msg(callbackClass(), "alloc"), "init")
		defer Release(obj)

		var a [maxFastArgs]uintptr

		floor := testing.AllocsPerRun(200, func() { msgSend(obj, Sel("self"), &a) })

		ping := testing.AllocsPerRun(200, func() { msgSend(obj, Sel("ping"), &a) }) - floor

		b := [maxFastArgs]uintptr{0x1000, 0x20, 7}
		view := testing.AllocsPerRun(200, func() { msgSend(obj, Sel("view:column:row:"), &b) }) - floor

		t.Logf("send floor %v; callback allocs: ping %v, view:column:row: %v", floor, ping, view)

		if ping > callbackVoidAllocs {
			t.Errorf("void callback: %v allocs, want <= %v", ping, callbackVoidAllocs)
		}

		if view > callbackViewAllocs {
			t.Errorf("view callback: %v allocs, want <= %v", view, callbackViewAllocs)
		}

		if got := ID(msgSend(obj, Sel("view:column:row:"), &b)); got != 0x1000^0x20^7 {
			t.Errorf("view:column:row: = %#x", got)
		}
	})
}

// TestGenericPathCosts logs what the message shapes that still take
// purego's reflective path cost, as the baseline for moving them.
func TestGenericPathCosts(t *testing.T) {
	type size struct{ W, H float64 }

	type nsRange struct{ Location, Length uint64 }

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	WithPool(func() {
		s := String("not a tagged pointer, long enough")
		v := Msg(Cls("NSValue"), "valueWithSize:", size{W: 1, H: 2})
		ms := Msg(Msg(Cls("NSMutableString"), "alloc"), "initWithString:", s)

		defer Release(ms)

		for _, c := range []struct {
			name string
			fn   func()
		}{
			{"Send[unnamed 16-byte float struct]", func() { _ = Send[size](v, "sizeValue") }},
			{"Msg(16-byte struct)", func() { _ = Msg(ms, "substringWithRange:", nsRange{Location: 1, Length: 3}) }},
			{"Msg(ID)", func() { _ = Msg(s, "isEqual:", s) }},
			{"Number", func() { _ = Number(1 << 40) }},
			{"ArrayItems(3)", func() { _ = ArrayItems(Array(s, s, s)) }},
		} {
			c.fn()
			t.Logf("%s: %v allocs per call", c.name, testing.AllocsPerRun(200, c.fn))
		}
	})
}
