//go:build darwin

package objc

import (
	"os"
	"runtime"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// callFrame mirrors purego v0.11.3's syscallArgs (syscall.go): the block its
// syscallX trampoline (sys_amd64.s, sys_arm64.s) loads the registers from and
// stores the results into. puregopin_test.go fails when purego is bumped, so
// the layout gets checked again against the new version.
type callFrame struct {
	_  structs.HostLayout
	fn uintptr
	// In: integer arguments; amd64 passes a[0..5] in rdi, rsi, rdx, rcx, r8,
	// r9 and arm64 a[0..7] in x0-x7; the rest go on the stack. Out: a[0] is
	// rax/x0, a[1] rdx/x1, a[2] errno.
	a [32]uintptr
	// In: xmm0-7 / d0-7. Out: f[0], f[1] are xmm0, xmm1 / d0, d1 (arm64 also
	// stores d2, d3 in f[2], f[3]).
	f  [8]uintptr
	r8 uintptr // arm64 indirect result register
}

// puregoSyscallX is the address of purego's syscallX trampoline, the code
// behind every purego.SyscallN and RegisterFunc call. It runs on the system
// stack through runtime.cgocall, which purego links to the same way.
//
//go:linkname puregoSyscallX github.com/ebitengine/purego.syscallXABI0
var puregoSyscallX uintptr

//go:linkname runtimeCgocall runtime.cgocall
func runtimeCgocall(fn uintptr, arg unsafe.Pointer) int32

// frames recycles call frames. A frame must not live on the goroutine
// stack: a Go callback during the call can grow the stack and move it,
// while the trampoline still holds the frame's address. purego pools its
// frames for the same reason.
var frames = sync.Pool{New: func() any { return new(callFrame) }}

// safeSend is the safety valve for the call paths added on top of purego:
// when it is set, every message that would use send, an NSRange argument
// packed into registers, or a float result read from registers goes back to
// purego.SyscallN or purego's reflective path instead. It is read once at
// startup, and the tests run with it both on and off.
//
// BQUI_OBJC_SAFE=1 turns the valve on and BQUI_OBJC_SAFE=0 turns it off.
// Unset, it is on for arm64 and off for amd64: the new paths have only run
// on amd64 (the VM), and a register-mapping slip on Apple silicon could
// hang the app at launch, since autorelease pools use send too. Make arm64
// default to the fast paths once `go test ./internal/objc ./internal/appkit`
// has passed there with BQUI_OBJC_SAFE=0.
//
// An app started from Finder or the Dock does not see shell variables. To
// set the valve for it, run `launchctl setenv BQUI_OBJC_SAFE 0` (or 1) and
// relaunch bqui (`launchctl unsetenv BQUI_OBJC_SAFE` undoes it), or start
// one instance with `open -n --env BQUI_OBJC_SAFE=0 bqui.app`.
var safeSend = safeMode(os.Getenv("BQUI_OBJC_SAFE"), runtime.GOARCH)

// safeMode reports whether the valve is on for the BQUI_OBJC_SAFE value env
// on architecture arch.
func safeMode(env, arch string) bool {
	switch env {
	case "1":
		return true
	case "0":
		return false
	default:
		return arch == "arm64"
	}
}

// SafeMode reports whether the safety valve is on (see safeSend).
func SafeMode() bool { return safeSend }

// send calls the C function fn (objc_msgSend or a runtime entry point) with
// id, sel and the four words of a in the first six integer argument
// registers, without allocating, and returns the integer result register
// and the first two float result registers. The float argument registers
// are zero.
//
// Rule: every word passed must be a value (an object, class, selector or C
// pointer, an integer, a bool), never a Go pointer. Nothing keeps a Go
// pointer's target alive or in place for the duration of the call here;
// purego.SyscallN, whose go:uintptrescapes does that, is the path for Go
// pointers (see newNSString). packInts never accepts one.
//
// With safeSend set, send goes through purego.SyscallN and returns zero
// float results; callers that read them check safeSend first.
func send(fn uintptr, id ID, sel SEL, a *[maxFastArgs]uintptr) (r, f0, f1 uintptr) {
	if safeSend {
		r, _, _ = purego.SyscallN(fn, uintptr(id), uintptr(sel), a[0], a[1], a[2], a[3])

		return r, 0, 0
	}

	c, _ := frames.Get().(*callFrame)
	*c = callFrame{fn: fn}
	c.a[0], c.a[1] = uintptr(id), uintptr(sel)
	c.a[2], c.a[3], c.a[4], c.a[5] = a[0], a[1], a[2], a[3]

	runtimeCgocall(puregoSyscallX, unsafe.Pointer(c))

	r, f0, f1 = c.a[0], c.f[0], c.f[1]
	frames.Put(c)

	return r, f0, f1
}
