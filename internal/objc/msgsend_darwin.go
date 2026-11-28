//go:build darwin

package objc

import (
	"reflect"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
)

// LibObjC is the Objective-C runtime library.
const LibObjC = "/usr/lib/libobjc.A.dylib"

// Entry points of the Objective-C runtime, resolved once at package init.
var (
	msgSendFn      uintptr
	msgSendStretFn uintptr // amd64 only
)

func init() {
	h, err := purego.Dlopen(LibObjC, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}

	msgSendFn = mustDlsym(h, "objc_msgSend")

	if runtime.GOARCH == "amd64" {
		msgSendStretFn = mustDlsym(h, "objc_msgSend_stret")
	}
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
