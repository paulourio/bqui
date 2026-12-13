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

// TestPasteTextRoundTrip checks NUL and non-ASCII text arrive whole, both
// ways (PasteboardString used to stop at the NUL), and that invalid UTF-8
// is replaced instead of copying nothing.
func TestPasteTextRoundTrip(t *testing.T) {
	for _, c := range []struct {
		in, read string
		length   uint64
	}{
		{"a\x00b€", "a\x00b€", 4},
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

// TestCopyToPasteboardAndNSStringSanitizeInvalidUTF8 checks that
// CopyToPasteboard preserves interior NUL bytes and replaces invalid UTF-8,
// and that appkit's nsString helper guards non-nullable AppKit selectors
// without altering objc.String's C-string semantics.
func TestCopyToPasteboardAndNSStringSanitizeInvalidUTF8(t *testing.T) {
	const bad = "bad\xffutf8"
	const wantBad = "bad\uFFFDutf8"

	onMain(t, func() {
		// objc.String keeps stringWithUTF8String: as its fast path and
		// converts text NSString refuses again, sanitized (P2-07).
		if got := objc.GoString(objc.String(bad)); got != wantBad {
			t.Fatalf("objc.String(invalid UTF-8) = %q, want %q", got, wantBad)
		}

		CopyToPasteboard("a\x00b")
		if gotLen := pasteboardLength(); gotLen != 3 {
			t.Errorf("CopyToPasteboard(NUL) UTF-16 len = %d, want 3", gotLen)
		}

		CopyToPasteboard(bad)
		if got := PasteboardString(); got != wantBad {
			t.Errorf("CopyToPasteboard(invalid UTF-8) = %q, want %q", got, wantBad)
		}

		lbl := Label(bad, 0)
		if got := StringValue(lbl); got != wantBad {
			t.Errorf("Label(invalid UTF-8) = %q, want %q", got, wantBad)
		}

		SetString(lbl, bad)
		if got := StringValue(lbl); got != wantBad {
			t.Errorf("SetString(invalid UTF-8) = %q, want %q", got, wantBad)
		}

		menu := newMenu(bad)
		defer objc.Release(menu)

		if got := objc.GoString(objc.Msg(menu, "title")); got != wantBad {
			t.Errorf("newMenu(invalid UTF-8) = %q, want %q", got, wantBad)
		}

		mi := buildItem(MenuItem{Title: bad})
		defer objc.Release(mi)

		if got := objc.GoString(objc.Msg(mi, "title")); got != wantBad {
			t.Errorf("buildItem(invalid UTF-8) = %q, want %q", got, wantBad)
		}

		secondaryTitle(mi, bad)
		if got := objc.GoString(objc.Msg(objc.Msg(mi, "attributedTitle"), "string")); got != wantBad {
			t.Errorf("secondaryTitle(invalid UTF-8) = %q, want %q", got, wantBad)
		}

		pop := PopUp([]string{bad}, 0, nil)
		if titles := PopUpTitles(pop); len(titles) != 1 || titles[0] != wantBad {
			t.Errorf("PopUp(invalid UTF-8) titles = %q, want [%q]", titles, wantBad)
		}

		lt := linkTitle(bad)
		defer objc.Release(lt)

		if got := objc.GoString(objc.Msg(lt, "string")); got != wantBad {
			t.Errorf("linkTitle(invalid UTF-8) = %q, want %q", got, wantBad)
		}
	})
}
