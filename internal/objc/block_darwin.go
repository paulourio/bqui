//go:build darwin

package objc

import (
	"unsafe"

	"github.com/ebitengine/purego"
)

// blockInvokeOffset is where a block literal keeps its invoke function:
// after isa (8 bytes) and the flags and reserved ints (4 each), as the
// Block ABI lays it out on 64-bit platforms.
const blockInvokeOffset = 16

// CallBlock calls the Objective-C block a method received (a WebKit
// decisionHandler, say) with integer or pointer args. The block must take
// only such arguments (a float would go in the wrong register) and return
// nothing. Call it while the method that received the block is still
// running: a block kept for later must be Block_copy'd and released,
// which this does not do. A nil block does nothing.
func CallBlock(block ID, args ...uintptr) {
	if block == Nil {
		return
	}

	p := uintptr(block)
	// The double indirection keeps go vet's unsafeptr check satisfied, as
	// in cString.
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&p))
	invoke := *(*uintptr)(unsafe.Add(ptr, blockInvokeOffset))

	purego.SyscallN(invoke, append([]uintptr{p}, args...)...)
}
