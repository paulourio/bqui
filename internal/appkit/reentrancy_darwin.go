//go:build darwin

package appkit

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
)

// maxReentrantOps caps how many reentrant mutations are recorded, so a
// mutation repeated in a hot callback cannot grow the record without bound.
const maxReentrantOps = 64

var (
	// delegateDepth counts active table/outline delegate callbacks (main
	// thread only). Mutating a table while one runs triggers AppKit's
	// "reentrant operation in its NSTableView delegate" warning (a future
	// assertion), so such calls are reported with their Go stack and
	// recorded for ReentrantMutations.
	delegateDepth int

	// reentrantOps holds the first maxReentrantOps reentrant mutations
	// (main thread only).
	reentrantOps []string

	// reentrancyOut receives the stack of each reentrant mutation.
	reentrancyOut io.Writer = os.Stderr
)

func enterDelegate() func() {
	delegateDepth++

	return func() { delegateDepth-- }
}

func checkReentrancy(op string) {
	if delegateDepth == 0 {
		return
	}

	if len(reentrantOps) < maxReentrantOps {
		reentrantOps = append(reentrantOps, op)
	}

	fmt.Fprintf(reentrancyOut, "bqui: table mutation %q inside a delegate callback:\n%s\n", op, debug.Stack())
}

// InDelegate reports whether a table or outline delegate callback is currently
// active on the main thread.
func InDelegate() bool { return delegateDepth > 0 }

// ReentrantMutations returns the table and outline mutations made inside
// one of their delegate callbacks so far (at most 64), oldest first. Call
// it on the main thread.
func ReentrantMutations() []string { return slices.Clone(reentrantOps) }
