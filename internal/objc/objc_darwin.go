//go:build darwin

// Package objc is bqui's thin layer over purego's Objective-C runtime
// bindings: framework loading, a selector cache, typed message sends, class
// registration, action targets, and main-thread dispatch through a
// CoreFoundation run-loop source on the main run loop (dispatch_darwin.go).
package objc

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"

	"github.com/ebitengine/purego"
	pobjc "github.com/ebitengine/purego/objc"
)

// ID is an Objective-C object pointer.
type ID = pobjc.ID

// SEL is an Objective-C selector.
type SEL = pobjc.SEL

// Class is an Objective-C class pointer.
type Class = pobjc.Class

// Nil is the nil object.
const Nil ID = 0

// Framework paths loaded by Load.
const (
	LibSystem  = "/usr/lib/libSystem.B.dylib"
	Foundation = "/System/Library/Frameworks/Foundation.framework/Foundation"
	AppKit     = "/System/Library/Frameworks/AppKit.framework/AppKit"
)

var (
	loadOnce sync.Once
	errLoad  error

	libsMu sync.Mutex
	libs   = make(map[string]uintptr)

	selMu    sync.RWMutex
	selCache = make(map[string]SEL)

	clsMu    sync.RWMutex
	clsCache = make(map[string]ID)
)

// Load dlopens Foundation and AppKit so their classes are registered with the
// Objective-C runtime, and prepares main-thread dispatch. It is idempotent.
func Load() error {
	loadOnce.Do(func() {
		for _, path := range []string{LibSystem, Foundation, AppKit} {
			if _, err := lib(path); err != nil {
				errLoad = err

				return
			}
		}

		errLoad = initDispatch()
	})

	return errLoad
}

func lib(path string) (uintptr, error) {
	libsMu.Lock()
	defer libsMu.Unlock()

	if h, ok := libs[path]; ok {
		return h, nil
	}

	h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return 0, fmt.Errorf("objc: dlopen %s: %w", path, err)
	}

	libs[path] = h

	return h, nil
}

// Symbol returns the address of an exported symbol of a loaded library.
func Symbol(path, name string) (uintptr, error) {
	h, err := lib(path)
	if err != nil {
		return 0, err
	}

	addr, err := purego.Dlsym(h, name)
	if err != nil {
		return 0, fmt.Errorf("objc: dlsym %s: %w", name, err)
	}

	return addr, nil
}

// Const returns the object stored in an exported framework constant such as
// NSString *const NSToolbarFlexibleSpaceItemIdentifier.
func Const(path, name string) (ID, error) {
	addr, err := Symbol(path, name)
	if err != nil {
		return Nil, err
	}

	// addr points at the constant's storage; read the object pointer from it.
	// The double indirection keeps go vet's unsafeptr check satisfied.
	return **(**ID)(unsafe.Pointer(&addr)), nil
}

// Sel returns the cached selector for name.
func Sel(name string) SEL {
	selMu.RLock()
	s, ok := selCache[name]
	selMu.RUnlock()

	if ok {
		return s
	}

	s = pobjc.RegisterName(name)

	selMu.Lock()
	selCache[name] = s
	selMu.Unlock()

	return s
}

// Cls returns the class object for name as an ID, ready to receive messages.
// Found classes are cached. Misses are not: a class can appear later, when a
// framework is loaded (Load) or a Go class is registered.
func Cls(name string) ID {
	clsMu.RLock()
	c, ok := clsCache[name]
	clsMu.RUnlock()

	if ok {
		return c
	}

	c = ID(pobjc.GetClass(name))
	if c != Nil {
		clsMu.Lock()
		clsCache[name] = c
		clsMu.Unlock()
	}

	return c
}

// New returns [[name alloc] init] (+1 retained).
func New(name string) ID {
	return Msg(Msg(Cls(name), "alloc"), "init")
}

// Msg sends sel to id and returns an object result. Messages with up to
// four integer-typed arguments (see packInts) skip purego's reflection.
func Msg(id ID, sel string, args ...any) ID {
	var a [maxFastArgs]uintptr
	if packInts(args, &a) {
		return ID(msgSend(id, Sel(sel), &a))
	}

	if checkShapes {
		checkArgShapes(sel, args)
	}

	return id.Send(Sel(sel), args...)
}

// MsgIDs sends sel to id with object, class or selector arguments (convert
// with ID(x)) and returns the object result. Unlike Msg it boxes nothing:
// with up to four arguments it neither reflects nor allocates. More
// arguments go through Msg.
func MsgIDs(id ID, sel string, args ...ID) ID {
	if len(args) > maxFastArgs {
		boxed := make([]any, len(args))
		for i, v := range args {
			boxed[i] = v
		}

		return Msg(id, sel, boxed...)
	}

	var a [maxFastArgs]uintptr
	for i, v := range args {
		a[i] = uintptr(v)
	}

	return ID(msgSend(id, Sel(sel), &a))
}

// Send sends sel to id and returns a result of type T (struct returns larger
// than 16 bytes are routed through objc_msgSend_stret on amd64). Integer,
// bool, float64, Size and Point results, and Rect results on arm64, with
// up to four integer-typed arguments skip purego's reflection, like Msg.
func Send[T any](id ID, sel string, args ...any) T {
	switch mode := resultMode[T](); mode {
	case resBool, resInt:
		var a [maxFastArgs]uintptr
		if packInts(args, &a) {
			return fromReg[T](msgSend(id, Sel(sel), &a), mode)
		}
	case resFloat:
		if !safeSend {
			var a [maxFastArgs]uintptr
			if packInts(args, &a) {
				_, f := send(msgSendFn, id, Sel(sel), &a)

				return fromFloatRegs[T](f)
			}
		}
	case resSlow:
	}

	if checkShapes {
		checkArgShapes(sel, args)
	}

	return sendFunc[T]()(id, Sel(sel), args...)
}

// RespondsTo reports whether id responds to sel.
func RespondsTo(id ID, sel string) bool {
	if id == Nil {
		return false
	}

	a := [maxFastArgs]uintptr{uintptr(Sel(sel))}

	return fromReg[bool](msgSend(id, Sel("respondsToSelector:"), &a), resBool)
}

// Retain retains id and returns it.
func Retain(id ID) ID {
	if id == Nil {
		return Nil
	}

	return Msg(id, "retain")
}

// Release releases id.
func Release(id ID) {
	if id != Nil {
		Msg(id, "release")
	}
}

// Autorelease releases id when the current autorelease pool drains.
func Autorelease(id ID) {
	if id != Nil {
		Msg(id, "autorelease")
	}
}

// String converts a Go string to an autoreleased NSString through
// stringWithUTF8String:. The text ends at the first NUL byte. Text that is
// not valid UTF-8, which NSString refuses, is converted again with each
// invalid byte (and each NUL) shown as U+FFFD, so String returns nil only
// when NSString fails for another reason.
func String(s string) ID {
	if id := newNSString(s); id != Nil {
		return id
	}

	return newNSString(validText(s))
}

// validText is s with each byte that is not valid UTF-8, and each NUL,
// replaced by U+FFFD: one replacement per byte, as the text views count
// them.
func validText(s string) string {
	var b strings.Builder

	b.Grow(len(s) + 8)

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == 0 {
			r = utf8.RuneError
		}

		b.WriteRune(r) // an invalid byte decodes as RuneError, size 1
		i += size
	}

	return b.String()
}

// GoString converts an NSString to a Go string (its UTF8String). An NSString
// containing U+0000 is cut at that character; nil yields "".
func GoString(s ID) string {
	if s == Nil {
		return ""
	}

	return utf8String(s)
}

// Number returns an autoreleased NSNumber holding v. Values below 2^55 are
// tagged pointers, so equal values are identical objects and need no
// lifetime management; bqui relies on that for outline item handles.
func Number(v uint64) ID {
	a := [maxFastArgs]uintptr{uintptr(v)}

	return ID(msgSend(Cls("NSNumber"), Sel("numberWithUnsignedLongLong:"), &a))
}

// Uint64 returns the unsigned value of an NSNumber (0 for nil).
func Uint64(n ID) uint64 {
	if n == Nil {
		return 0
	}

	return Send[uint64](n, "unsignedLongLongValue")
}

// Array builds an autoreleased NSArray from items.
func Array(items ...ID) ID {
	a := [maxFastArgs]uintptr{uintptr(len(items))}
	arr := ID(msgSend(Cls("NSMutableArray"), Sel("arrayWithCapacity:"), &a))

	for _, it := range items {
		MsgIDs(arr, "addObject:", it)
	}

	return arr
}

// ArrayItems returns the elements of an NSArray.
func ArrayItems(arr ID) []ID {
	if arr == Nil {
		return nil
	}

	n := Send[uint64](arr, "count")
	out := make([]ID, 0, n)

	for i := range n {
		a := [maxFastArgs]uintptr{uintptr(i)}
		out = append(out, ID(msgSend(arr, Sel("objectAtIndex:"), &a)))
	}

	return out
}

// WithPool runs fn inside an autorelease pool. Pools are per thread and must
// be popped in LIFO order on the thread that pushed them, so the goroutine
// stays on its OS thread until the pool is popped, also when fn panics.
func WithPool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var none [maxFastArgs]uintptr

	tok, _ := send(poolPushFn, Nil, 0, &none)
	defer popPool(tok)

	fn()
}

// popPool pops the autorelease pool tok, passed as the first argument.
func popPool(tok uintptr) {
	var none [maxFastArgs]uintptr

	send(poolPopFn, ID(tok), 0, &none)
}

// objcSuper mirrors struct objc_super: the receiver and the class whose
// implementation of the selector runs.
type objcSuper struct {
	receiver ID
	class    ID
}

// superFuncs holds one purego-registered objc_msgSendSuper wrapper per
// result type, as sendFuncs does for objc_msgSend.
var superFuncs sync.Map

// SendSuperOf sends cmd to self, starting the method lookup at super (the
// class whose implementation runs, such as Cls("NSWindow") from an override
// on a Go subclass of NSWindow), and returns its result as T. It is the only
// super call overrides use: purego's ID.SendSuper starts from self's dynamic
// class, and when AppKit or KVO isa-swizzles an instance to a runtime
// subclass of the Go class, that call re-enters the override until the
// stack overflows (TestNoDynamicSuperCalls enforces this). T must be
// returned in registers (an integer, bool, pointer or ID):
// objc_msgSendSuper_stret is not wired.
//
// An integer or bool result with up to four integer-typed arguments (see
// packInts) skips purego's reflection, as Msg does: AppKit calls some
// overrides for every row a table prepares. Such a call allocates nothing
// without arguments, but an argument that does not fit an interface
// without boxing (an ID, say) costs about two allocations: its box and
// the variadic slice, which escapes to the reflective path. SendSuperIDs
// allocates nothing.
func SendSuperOf[T any](self, super ID, cmd SEL, args ...any) T {
	if mode := resultMode[T](); !safeSend && (mode == resBool || mode == resInt) {
		var a [maxFastArgs]uintptr
		if packInts(args, &a) {
			return fromReg[T](sendSuper(self, super, cmd, &a), mode)
		}
	}

	if checkShapes {
		checkArgShapes(selName(cmd), args)
	}

	sup := &objcSuper{receiver: self, class: super}
	r := superFunc[T]()(sup, cmd, args...)
	runtime.KeepAlive(sup)

	return r
}

// SendSuperIDs is SendSuperOf[ID] with object, class or selector
// arguments (convert with ID(x)), as MsgIDs is to Msg: with up to four
// arguments it boxes nothing and allocates nothing.
func SendSuperIDs(self, super ID, cmd SEL, args ...ID) ID {
	if safeSend || len(args) > maxFastArgs {
		boxed := make([]any, len(args))
		for i, v := range args {
			boxed[i] = v
		}

		return SendSuperOf[ID](self, super, cmd, boxed...)
	}

	var a [maxFastArgs]uintptr
	for i, v := range args {
		a[i] = uintptr(v)
	}

	return ID(sendSuper(self, super, cmd, &a))
}

// supers recycles the objc_super blocks of sendSuper. A block must not
// live on the goroutine stack, which a Go callback during the call can
// move; heap objects stay in place.
var supers = sync.Pool{New: func() any { return new(objcSuper) }}

// sendSuper calls objc_msgSendSuper through send with an objc_super for
// self and super, and returns the integer result register. The block is
// the one Go pointer send passes: it comes from supers, so it is on the
// heap, which never moves, and KeepAlive holds it until the call returns.
func sendSuper(self, super ID, cmd SEL, a *[maxFastArgs]uintptr) uintptr {
	sup, _ := supers.Get().(*objcSuper)
	sup.receiver, sup.class = self, super

	r, _ := send(msgSendSuperFn, ID(unsafe.Pointer(sup)), cmd, a)
	runtime.KeepAlive(sup)

	*sup = objcSuper{}
	supers.Put(sup)

	return r
}

func superFunc[T any]() func(*objcSuper, SEL, ...any) T {
	t := reflect.TypeFor[T]()
	if f, ok := superFuncs.Load(t); ok {
		if fn, ok := f.(func(*objcSuper, SEL, ...any) T); ok {
			return fn
		}
	}

	var fn func(*objcSuper, SEL, ...any) T

	purego.RegisterFunc(&fn, msgSendSuperFn)

	if f, loaded := superFuncs.LoadOrStore(t, fn); loaded {
		if prev, ok := f.(func(*objcSuper, SEL, ...any) T); ok {
			return prev
		}
	}

	return fn
}

// MsgBool sends sel with one BOOL argument without boxing or escaping.
func MsgBool(id ID, sel string, v bool) ID {
	var a [maxFastArgs]uintptr
	if v {
		a[0] = 1
	}

	return ID(msgSend(id, Sel(sel), &a))
}

// MsgInt sends sel with one signed 64-bit integer argument (NSInteger) without boxing.
func MsgInt(id ID, sel string, v int64) ID {
	a := [maxFastArgs]uintptr{signExtend(v)}

	return ID(msgSend(id, Sel(sel), &a))
}

// MsgUint sends sel with one unsigned 64-bit integer argument (NSUInteger) without boxing.
func MsgUint(id ID, sel string, v uint64) ID {
	a := [maxFastArgs]uintptr{uintptr(v)}

	return ID(msgSend(id, Sel(sel), &a))
}

// SendBoolInt sends sel with one NSInteger argument and returns a BOOL without boxing.
func SendBoolInt(id ID, sel string, v int64) bool {
	a := [maxFastArgs]uintptr{signExtend(v)}

	return fromReg[bool](msgSend(id, Sel(sel), &a), resBool)
}

// SendIntID sends sel with one object argument and returns an NSInteger without boxing.
func SendIntID(id ID, sel string, arg ID) int64 {
	a := [maxFastArgs]uintptr{uintptr(arg)}

	return fromReg[int64](msgSend(id, Sel(sel), &a), resInt)
}
