//go:build darwin

package objc

import (
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
)

// LibObjC is the Objective-C runtime library.
const LibObjC = "/usr/lib/libobjc.A.dylib"

// Entry points of the Objective-C runtime, resolved once at package init.
var (
	msgSendFn      uintptr
	msgSendSuperFn uintptr
	msgSendStretFn uintptr // amd64 only
	poolPushFn     uintptr
	poolPopFn      uintptr

	selUTF8String         SEL
	selStringWithUTF8Cstr SEL
	clsNSString           atomic.Uintptr
)

func init() {
	h, err := purego.Dlopen(LibObjC, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}

	msgSendFn = mustDlsym(h, "objc_msgSend")
	msgSendSuperFn = mustDlsym(h, "objc_msgSendSuper")
	// What clang emits for @autoreleasepool; not in the public headers but
	// part of the runtime's stable ABI.
	poolPushFn = mustDlsym(h, "objc_autoreleasePoolPush")
	poolPopFn = mustDlsym(h, "objc_autoreleasePoolPop")

	if runtime.GOARCH == "amd64" {
		msgSendStretFn = mustDlsym(h, "objc_msgSend_stret")
	}

	selUTF8String = Sel("UTF8String")
	selStringWithUTF8Cstr = Sel("stringWithUTF8String:")
}

func mustDlsym(h uintptr, name string) uintptr {
	addr, err := purego.Dlsym(h, name)
	if err != nil {
		panic(err)
	}

	return addr
}

// maxRegStructSize is the largest struct returned in registers on amd64;
// larger ones go through objc_msgSend_stret (same rule as purego's Send).
const maxRegStructSize = 16

// sendFuncs holds one purego-registered objc_msgSend wrapper per result
// type, keyed by reflect.Type. purego's own Send registers a new function,
// with reflection, on every call.
var sendFuncs sync.Map

// sendFunc returns the registered objc_msgSend wrapper returning T.
func sendFunc[T any]() func(ID, SEL, ...any) T {
	t := reflect.TypeFor[T]()
	if f, ok := sendFuncs.Load(t); ok {
		if fn, ok := f.(func(ID, SEL, ...any) T); ok {
			return fn
		}
	}

	sym := msgSendFn
	if runtime.GOARCH == "amd64" && t.Kind() == reflect.Struct && t.Size() > maxRegStructSize {
		sym = msgSendStretFn
	}

	var fn func(ID, SEL, ...any) T

	purego.RegisterFunc(&fn, sym)

	// Another goroutine may have registered the same type first; use that
	// one, so each type keeps a single registration.
	if f, loaded := sendFuncs.LoadOrStore(t, fn); loaded {
		if prev, ok := f.(func(ID, SEL, ...any) T); ok {
			return prev
		}
	}

	return fn
}

// maxFastArgs is the number of message arguments the fast path takes. With
// the receiver and selector that makes six integer registers, which both
// the amd64 (rdi-r9) and arm64 (x0-x7) conventions pass without touching
// the stack.
const maxFastArgs = 4

// packInts stores args as integer register values and reports whether all
// of them qualify. Only the exact types listed do; anything else (pointers,
// floats, other structs, strings, other named types) goes through purego,
// which handles their ABI and lifetime. Narrow values are sign- or
// zero-extended to 64 bits, as purego does; both ABIs accept that.
//
// A Range takes two words, Location then Length. Both ABIs pass a 16-byte
// struct of two integers in two consecutive integer registers when two are
// free (SysV classifies it INTEGER/INTEGER, AAPCS64 as a composite of two
// doublewords), and with at most four words after self and _cmd they always
// are. The safety valve (safeSend) turns that off.
func packInts(args []any, a *[maxFastArgs]uintptr) bool {
	if len(args) > maxFastArgs {
		return false
	}

	n := 0

	for _, arg := range args {
		if r, ok := arg.(Range); ok {
			if safeSend || n+2 > maxFastArgs {
				return false
			}

			a[n], a[n+1] = uintptr(r.Location), uintptr(r.Length)
			n += 2

			continue
		}

		if n == maxFastArgs || !packInt(arg, &a[n]) {
			return false
		}

		n++
	}

	return true
}

// Word is an explicit non-pointer machine word (for example a C NULL or raw
// bit pattern) passed to objc.Msg / objc.Send on the integer fast path. Raw
// uintptr is rejected by packInts so callers converting a Go pointer to
// uintptr always route through purego rather than the no-barrier send path.
type Word uintptr

// packInt stores one integer-typed argument (see packInts) in w.
func packInt(arg any, w *uintptr) bool {
	switch v := arg.(type) {
	case ID:
		*w = uintptr(v)
	case SEL:
		*w = uintptr(v)
	case Class:
		*w = uintptr(v)
	case Word:
		*w = uintptr(v)
	case uint:
		*w = uintptr(v)
	case uint64:
		*w = uintptr(v)
	case uint32:
		*w = uintptr(v)
	case uint16:
		*w = uintptr(v)
	case uint8:
		*w = uintptr(v)
	case int:
		*w = signExtend(int64(v))
	case int64:
		*w = signExtend(v)
	case int32:
		*w = signExtend(int64(v))
	case int16:
		*w = signExtend(int64(v))
	case int8:
		*w = signExtend(int64(v))
	case bool:
		*w = 0
		if v {
			*w = 1
		}
	default:
		return false
	}

	return true
}

// signExtend returns the 64-bit two's-complement register image of v.
func signExtend(v int64) uintptr {
	return uintptr(v) //nolint:gosec // reinterpreting the bits is the point
}

// msgSend calls objc_msgSend through send, which neither reflects nor
// allocates, and returns the integer result register. Only integer
// arguments may take this path. Registers beyond the method's arity are
// scratch in both ABIs, so passing all four is harmless.
func msgSend(id ID, sel SEL, a *[maxFastArgs]uintptr) uintptr {
	r, _ := send(msgSendFn, id, sel, a)

	return r
}

type resMode uint8

const (
	resSlow resMode = iota
	resBool
	resInt
	resFloat
)

// resultMode classifies how T is read from objc_msgSend's return
// registers: resBool and resInt from the integer result register (see
// fromReg), resFloat (one float register for the
// float64 kinds, two for Size and Point, four for Rect on arm64) or resSlow
// (purego's reflective wrapper). Both ABIs return a double in xmm0/d0 and a
// struct of two doubles in xmm0:xmm1 (SysV SSE/SSE) or d0:d1 (an AAPCS64
// HFA); AAPCS64 returns a struct of four doubles in d0-d3 too, where amd64
// returns it in memory (objc_msgSend_stret, purego's path). objc_msgSend
// clears those registers for a nil receiver. float32 and other structs are
// left to purego: no hot message returns them. The type switch covers the
// hot result types without reflection; resultModeSlow classifies the rest
// by kind.
func resultMode[T any]() resMode {
	var zero T
	switch any(zero).(type) {
	case bool:
		return resBool
	case int, int64, int32, uint, uint64, uint32, uintptr, ID, SEL, Class, Word:
		return resInt
	case float64, Size, Point:
		return resFloat
	case Rect:
		if runtime.GOARCH == "arm64" {
			return resFloat
		}

		return resSlow
	default:
		return resultModeSlow[T]()
	}
}

func resultModeSlow[T any]() resMode {
	switch k := reflect.TypeFor[T]().Kind(); {
	case k == reflect.Bool:
		return resBool
	case k >= reflect.Int && k <= reflect.Uintptr:
		return resInt
	case k == reflect.Float64:
		return resFloat
	default:
		return resSlow
	}
}

// fromReg converts the integer result register to T, which resultMode
// classified as mode (resBool or resInt). Both targets are little-endian, so
// the first sizeof(T) bytes of r are its low bytes: reading them truncates,
// and the bits above the result's width, which the callee leaves undefined,
// are ignored. BOOL is normalized the way purego does it: any non-zero low
// byte is true.
func fromReg[T any](r uintptr, mode resMode) T {
	if mode == resBool {
		b := r&0xff != 0

		return *(*T)(unsafe.Pointer(&b))
	}

	return *(*T)(unsafe.Pointer(&r))
}

// fromFloatRegs converts the float result registers to T, which
// resultMode classified as resFloat: the bits of f[0], f[1] and so on, in
// field order.
func fromFloatRegs[T any](f [4]uintptr) T {
	return *(*T)(unsafe.Pointer(&f))
}

// cstrPoolBufSize covers a grid cell's text (results.MaxCellRunes, 500
// runes, at most 2000 bytes of UTF-8) and its NUL without a heap
// allocation per call; longer strings take purego's path. Pooled buffers
// live on the Go heap, which does not move objects (see send).
const cstrPoolBufSize = 2048

var cstrBufs = sync.Pool{New: func() any { return new([cstrPoolBufSize]byte) }}

func nsStringClass() ID {
	if c := clsNSString.Load(); c != 0 {
		return ID(c)
	}

	return nsStringClassSlow()
}

//go:noinline
func nsStringClassSlow() ID {
	c := Cls("NSString")
	if c != Nil {
		clsNSString.Store(uintptr(c))
	}

	return c
}

// newNSString returns [NSString stringWithUTF8String:s]. s is copied into a
// NUL-terminated buffer (a pooled one when it fits, which the call keeps
// alive) unless it is long and already ends with NUL (purego does the
// same), so the C string ends at the first NUL either way.
func newNSString(s string) ID {
	cls := nsStringClass()
	if !safeSend && uint(len(s)) < cstrPoolBufSize {
		buf, _ := cstrBufs.Get().(*[cstrPoolBufSize]byte)
		n := copy(buf[:len(s)], s)
		buf[n] = 0

		a := [maxFastArgs]uintptr{uintptr(unsafe.Pointer(&buf[0]))}
		r := msgSend(cls, selStringWithUTF8Cstr, &a)
		runtime.KeepAlive(buf)
		cstrBufs.Put(buf)

		return ID(r)
	}

	var b []byte
	if strings.HasSuffix(s, "\x00") {
		b = unsafe.Slice(unsafe.StringData(s), len(s))
	} else {
		b = make([]byte, len(s)+1)
		copy(b, s)
	}

	// The pointer conversion must stay inside the call expression: that is
	// what makes SyscallN's go:uintptrescapes keep b alive and in place.
	r, _, _ := purego.SyscallN(msgSendFn, uintptr(cls), uintptr(selStringWithUTF8Cstr),
		uintptr(unsafe.Pointer(&b[0])))
	runtime.KeepAlive(b)

	return ID(r)
}

// utf8String returns the UTF-8 bytes of the NSString s up to the first NUL,
// copied into Go memory.
func utf8String(s ID) string {
	// The result is a C pointer into storage the NSString owns; only its
	// value passes through send.
	var none [maxFastArgs]uintptr

	return cString(msgSend(s, selUTF8String, &none))
}

// cString copies the NUL-terminated C string at p ("" for NULL).
func cString(p uintptr) string {
	// The double indirection keeps go vet's unsafeptr check satisfied, as
	// in Const.
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&p))
	if ptr == nil {
		return ""
	}

	n := 0
	for *(*byte)(unsafe.Add(ptr, n)) != 0 {
		n++
	}

	return string(unsafe.Slice((*byte)(ptr), n))
}
