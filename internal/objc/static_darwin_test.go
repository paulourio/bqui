//go:build darwin

package objc

import (
	"strings"
	"sync"
	"testing"
)

func TestStaticString(t *testing.T) {
	// Long enough not to be a tagged pointer, so its retain count is real.
	text := "BQUITestStaticString-" + strings.Repeat("x", 40)

	a := StaticString(text)
	if a == Nil {
		t.Fatal("StaticString returned nil")
	}

	if b := StaticString(text); b != a {
		t.Errorf("second StaticString = %#x, want %#x", b, a)
	}

	if got := GoString(a); got != text {
		t.Errorf("GoString = %q, want %q", got, text)
	}

	if got := GoString(StaticString("cut\x00here")); got != "cut" {
		t.Errorf("embedded NUL: %q, want %q", got, "cut")
	}

	before := retainCount(a)

	WithPool(func() { Msg(Msg(a, "retain"), "autorelease") })

	if after := retainCount(a); after != before {
		t.Errorf("retainCount after a drained pool = %d, want %d", after, before)
	}
}

func TestStaticStringInvalidUTF8(t *testing.T) {
	staticMu.RLock()
	n := len(staticStrings)
	staticMu.RUnlock()

	for range 2 {
		if got := StaticString("\xff\xfe"); got != Nil {
			t.Errorf("invalid UTF-8 = %#x, want nil", got)
		}
	}

	staticMu.RLock()
	defer staticMu.RUnlock()

	if len(staticStrings) != n {
		t.Errorf("invalid UTF-8 was cached: %d entries, want %d", len(staticStrings), n)
	}
}

func TestStaticStringConcurrent(t *testing.T) {
	const n = 8

	text := "BQUITestStaticConcurrent-" + strings.Repeat("y", 40)
	got := make([]ID, n)

	var wg sync.WaitGroup

	for i := range n {
		wg.Go(func() { got[i] = StaticString(text) })
	}

	wg.Wait()

	for i, id := range got {
		if id == Nil || id != got[0] {
			t.Fatalf("goroutine %d got %#x, goroutine 0 %#x", i, id, got[0])
		}
	}

	if again := StaticString(text); again != got[0] {
		t.Errorf("cached %#x, want %#x", again, got[0])
	}
}

func TestStaticStringAllocs(t *testing.T) {
	StaticString("BQUITestStaticAllocs")
	allocBound(t, "StaticString hit", 0, func() { _ = StaticString("BQUITestStaticAllocs") })
}
