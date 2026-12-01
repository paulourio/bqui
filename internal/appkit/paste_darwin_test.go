//go:build darwin

package appkit

import (
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// pasteboardLength is the UTF-16 length of the pasteboard's plain text.
func pasteboardLength() uint64 {
	pb := objc.Msg(objc.Cls("NSPasteboard"), "generalPasteboard")

	return objc.Send[uint64](objc.Msg(pb, "stringForType:", objc.String("public.utf8-plain-text")), "length")
}

// TestPasteTextOffMain builds a 32 MiB text off the main thread and
// times what is left for the main thread: the pasteboard write.
func TestPasteTextOffMain(t *testing.T) {
	text := strings.Repeat("0123456789abcdef", 2<<20) // 32 MiB

	built := make(chan PasteText)

	go func() { built <- NewPasteText(text) }()

	p := <-built

	var (
		took   time.Duration
		length uint64
	)

	onMain(t, func() {
		start := time.Now()
		p.Copy()
		took = time.Since(start)
		length = pasteboardLength()
	})

	t.Logf("main thread: %v for %d bytes", took, len(text))

	if took > 50*time.Millisecond {
		t.Errorf("Copy took %v on the main thread, want under 50 ms", took)
	}

	if length != uint64(len(text)) {
		t.Errorf("pasteboard length = %d, want %d", length, len(text))
	}
}

// TestPasteTextRoundTrip checks NUL and non-ASCII text arrive whole
// (GoString stops at the NUL, so the length is checked too), and that
// invalid UTF-8 is replaced instead of copying nothing.
func TestPasteTextRoundTrip(t *testing.T) {
	for _, c := range []struct {
		in, read string
		length   uint64
	}{
		{"a\x00b€", "a", 4},
		{"héllo ✓", "héllo ✓", 7},
		{"x\xffy", "x�y", 3},
		{"", "", 0},
	} {
		p := NewPasteText(c.in)

		var (
			got    string
			length uint64
		)

		onMain(t, func() {
			CopyToPasteboard("-marker-")
			p.Copy()
			p.Copy() // a second Copy does nothing
			got, length = PasteboardString(), pasteboardLength()
		})

		if got != c.read || length != c.length {
			t.Errorf("%q: pasted %q, length %d; want %q, %d", c.in, got, length, c.read, c.length)
		}
	}
}

// TestPasteTextDrop checks a dropped text leaves the pasteboard alone.
func TestPasteTextDrop(t *testing.T) {
	onMain(t, func() { CopyToPasteboard("-marker-") })

	p := NewPasteText("dropped")
	p.Drop()
	p.Drop() // idempotent

	onMain(t, func() {
		p.Copy() // after Drop: nothing

		if got := PasteboardString(); got != "-marker-" {
			t.Errorf("pasteboard = %q after Drop", got)
		}
	})
}
