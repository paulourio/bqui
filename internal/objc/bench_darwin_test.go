//go:build darwin

package objc

import (
	"runtime"
	"testing"

	"github.com/ebitengine/purego"
)

// Bridge costs per call, to compare against what one table cell needs.

func BenchmarkMsgID(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	WithPool(func() {
		s := Retain(String("hello world, not tagged"))
		defer Release(s)

		b.ReportAllocs()

		for b.Loop() {
			_ = Msg(s, "self")
		}
	})
}

func BenchmarkSendUint64(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	WithPool(func() {
		s := Retain(String("hello world, not tagged"))
		defer Release(s)

		b.ReportAllocs()

		for b.Loop() {
			_ = Send[uint64](s, "length")
		}
	})
}

// BenchmarkSendUint64Cached: the same call through a function registered once.
func BenchmarkSendUint64Cached(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	sym, err := Symbol("/usr/lib/libobjc.A.dylib", "objc_msgSend")
	if err != nil {
		b.Fatal(err)
	}

	var fn func(ID, SEL) uint64

	purego.RegisterFunc(&fn, sym)
	sel := Sel("length")

	WithPool(func() {
		s := Retain(String("hello world, not tagged"))
		defer Release(s)

		b.ReportAllocs()

		for b.Loop() {
			_ = fn(s, sel)
		}
	})
}

// BenchmarkSyscallFloor: raw purego.SyscallN, the floor for any message.
func BenchmarkSyscallFloor(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	sym, err := Symbol("/usr/lib/libobjc.A.dylib", "objc_msgSend")
	if err != nil {
		b.Fatal(err)
	}

	sel := uintptr(Sel("length"))

	WithPool(func() {
		s0 := Retain(String("hello world, not tagged"))
		defer Release(s0)
		s := uintptr(s0)

		b.ReportAllocs()

		for b.Loop() {
			_, _, _ = purego.SyscallN(sym, s, sel)
		}
	})
}

func BenchmarkCls(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	b.ReportAllocs()

	for b.Loop() {
		_ = Cls("NSString")
	}
}

func BenchmarkClsCached(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	c := Cls("NSString")

	b.ReportAllocs()

	for b.Loop() {
		_ = c
	}
}

func BenchmarkSel(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	b.ReportAllocs()

	for b.Loop() {
		_ = Sel("tableView:viewForTableColumn:row:")
	}
}

func BenchmarkString(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	b.ReportAllocs()

	WithPool(func() {
		for b.Loop() {
			_ = String("2024-01-02 03:04:05.123456 UTC")
		}
	})
}

func BenchmarkGoString(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	WithPool(func() {
		s := Retain(String("c12 column identifier"))
		defer Release(s)

		b.ReportAllocs()

		for b.Loop() {
			_ = GoString(s)
		}
	})
}

func BenchmarkWithPool(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	b.ReportAllocs()

	for b.Loop() {
		WithPool(func() {})
	}
}

// BenchmarkMainDrain: one objc.Main and the drain pass that runs it, as
// the stall watchdog's ping costs.
func BenchmarkMainDrain(b *testing.B) {
	resetBenchPending(b)

	fn := func() {}

	b.ReportAllocs()

	for b.Loop() {
		Main(fn)
		drainMain(0)
	}
}

// BenchmarkMainDrainBatch64: 64 objc.Main calls drained in one pass, per
// closure, as a burst of UI updates costs.
func BenchmarkMainDrainBatch64(b *testing.B) {
	resetBenchPending(b)

	const batch = 64

	fn := func() {}

	b.ReportAllocs()

	for b.Loop() {
		for range batch {
			Main(fn)
		}

		drainMain(0)
	}

	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*batch), "ns/closure")
}

// resetBenchPending empties the main queue before and after a benchmark.
func resetBenchPending(b *testing.B) {
	reset := func() {
		pendingMu.Lock()
		pending = nil
		pendingDropped = 0
		pendingMu.Unlock()
	}

	reset()
	b.Cleanup(reset)
}

func BenchmarkRegistryGet(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var r Registry[int]

	r.Put(ID(42), 1)

	b.ReportAllocs()

	for b.Loop() {
		_, _ = r.Get(ID(42))
	}
}

func BenchmarkMsgIDArg(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	WithPool(func() {
		key := Retain(String("key, not tagged pointer"))
		defer Release(key)

		dict := Retain(Msg(Cls("NSDictionary"), "dictionaryWithObject:forKey:", key, key))
		defer Release(dict)

		b.ReportAllocs()

		for b.Loop() {
			_ = Msg(dict, "objectForKey:", key)
		}
	})
}

func BenchmarkSendBool(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	WithPool(func() {
		s := Retain(String("hello world, not tagged"))
		defer Release(s)

		b.ReportAllocs()

		for b.Loop() {
			_ = Send[bool](s, "isEqual:", s)
		}
	})
}

func BenchmarkSendFloat64(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	WithPool(func() {
		n := Retain(Msg(Cls("NSNumber"), "numberWithDouble:", 3.25))
		defer Release(n)

		b.ReportAllocs()

		for b.Loop() {
			_ = Send[float64](n, "doubleValue")
		}
	})
}

func BenchmarkSendRect(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	WithPool(func() {
		v := Retain(Msg(Cls("NSValue"), "valueWithRect:", rect{X: 1, Y: 2, W: 3, H: 4}))
		defer Release(v)

		b.ReportAllocs()

		for b.Loop() {
			_ = Send[rect](v, "rectValue")
		}
	})
}

func BenchmarkNew(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	b.ReportAllocs()

	for b.Loop() {
		Release(New("NSObject"))
	}
}
