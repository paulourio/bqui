//go:build darwin

package objc

import (
	"strings"
	"sync"
)

var (
	staticMu      sync.RWMutex
	staticStrings = make(map[string]ID)
)

// StaticString returns an NSString holding s that lives for the rest of the
// process: it is created once per distinct s, cached, and never released.
// Callers need no pool or retain for it, and a cache hit costs a map lookup
// instead of a C string copy and a send. Use it only for small fixed sets
// of strings, such as view identifiers and dictionary keys: every distinct s
// stays in memory for good.
//
// As with String, the text ends at the first NUL, and invalid UTF-8 yields
// nil, which is not cached.
func StaticString(s string) ID {
	staticMu.RLock()
	id, ok := staticStrings[s]
	staticMu.RUnlock()

	if ok {
		return id
	}

	WithPool(func() { id = Retain(newNSString(s)) })

	if id == Nil {
		return Nil
	}

	staticMu.Lock()
	defer staticMu.Unlock()

	// Another goroutine may have created it meanwhile; keep the first.
	if prev, ok := staticStrings[s]; ok {
		Release(id)

		return prev
	}

	staticStrings[strings.Clone(s)] = id

	return id
}
