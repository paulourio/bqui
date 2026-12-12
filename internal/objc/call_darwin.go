//go:build darwin

package objc

import (
	"fmt"
	"os"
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
// The fast paths are the default on both architectures; make vm-test runs
// the objc and appkit tests both ways on Apple silicon. BQUI_OBJC_SAFE=1
// turns the valve on, as an escape hatch should a register-mapping slip
// show up on some machine: autorelease pools use send too, so such a slip
// could hang the app at launch. Any other value leaves the valve off, and
// the app logs a warning at launch (SafeModeWarning).
//
// An app started from Finder or the Dock does not see shell variables. To
// set the valve for it, run `launchctl setenv BQUI_OBJC_SAFE 1` and
// relaunch bqui (`launchctl unsetenv BQUI_OBJC_SAFE` undoes it), or start
// one instance with `open -n --env BQUI_OBJC_SAFE=1 bqui.app`.
var safeSend = safeMode(safeEnv)

// safeEnv is the BQUI_OBJC_SAFE value read at startup.
var safeEnv = os.Getenv("BQUI_OBJC_SAFE")

// safeMode reports whether the valve is on for the BQUI_OBJC_SAFE value env.
func safeMode(env string) bool { return env == "1" }

// safeModeWarning says why the BQUI_OBJC_SAFE value env is ignored, or
// returns "" for the values the valve knows: none, 0 and 1.
func safeModeWarning(env string) string {
	switch env {
	case "", "0", "1":
		return ""
	default:
		return fmt.Sprintf("BQUI_OBJC_SAFE=%q ignored: set it to 1 to turn the objc safety valve on", env)
	}
}

// SafeMode reports whether the safety valve is on (see safeSend).
func SafeMode() bool { return safeSend }

// SafeModeWarning returns a warning when BQUI_OBJC_SAFE holds a value the
// valve ignores, which leaves it off, and "" otherwise.
func SafeModeWarning() string { return safeModeWarning(safeEnv) }

// send calls the C function fn (objc_msgSend or a runtime entry point) with
// id, sel and the four words of a in the first six integer argument
// registers, without allocating, and returns the integer result register
// and the float result registers the trampoline stores: xmm0, xmm1 on
// amd64 (f[2] and f[3] are zero), d0-d3 on arm64. The float argument
// registers are zero.
//
// Rule: every word passed must be a value (an object, class, selector, Word,
// C pointer, integer, or bool), never a Go pointer. Nothing keeps a Go
// pointer's target alive or in place for the duration of the call here;
// purego.SyscallN, whose go:uintptrescapes does that, is the path for Go
// pointers. packInts rejects raw uintptr (accepting only explicit
// non-pointer Word values) so Go pointers always fall back to purego.
// The two exceptions are pooled heap objects that the caller keeps alive
// with runtime.KeepAlive until the call returns (the heap does not move
// objects): sendSuper's objc_super block and newNSString's C-string buffer.
//
// With safeSend set, send goes through purego.SyscallN and returns zero
// float results; callers that read them check safeSend first.
func send(fn uintptr, id ID, sel SEL, a *[maxFastArgs]uintptr) (r uintptr, f [4]uintptr) {
	if safeSend {
		r, _, _ = purego.SyscallN(fn, uintptr(id), uintptr(sel), a[0], a[1], a[2], a[3])

		return r, f
	}

	c, _ := frames.Get().(*callFrame)
	*c = callFrame{fn: fn}
	c.a[0], c.a[1] = uintptr(id), uintptr(sel)
	c.a[2], c.a[3], c.a[4], c.a[5] = a[0], a[1], a[2], a[3]

	runtimeCgocall(puregoSyscallX, unsafe.Pointer(c))

	r, f = c.a[0], [4]uintptr{c.f[0], c.f[1], c.f[2], c.f[3]}
	frames.Put(c)

	return r, f
}
