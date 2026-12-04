//go:build darwin

package appkit

import (
	"runtime"
	"strings"
	"sync/atomic"
	"unicode/utf8"
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// PasteText is text for the general pasteboard, held as the UTF-8 NSData
// the pasteboard stores for plain text and built off the main thread
// (NewPasteText). Copy puts it on the pasteboard and Drop discards it;
// the first of them releases it.
//
// Data rather than an NSString: setString:forType: converts the string
// to UTF-8 on the main thread, about 35 ms for 32 MiB in the test VM,
// where setData:forType: takes about 4 ms.
type PasteText struct {
	data *atomic.Uintptr // retained NSData; 0 once copied or dropped
}

// NewPasteText copies text into an NSData on the calling goroutine: work
// proportional to the text, kept off the main thread. The text stays
// whole, NUL bytes included; invalid UTF-8 is replaced (U+FFFD), as a
// plain-text pasteboard item must be valid UTF-8.
func NewPasteText(text string) PasteText {
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "�")
	}

	var id objc.ID

	objc.WithPool(func() {
		alloc := objc.Msg(objc.Cls("NSData"), "alloc")
		if text == "" {
			id = objc.Msg(alloc, "init")

			return
		}

		var pin runtime.Pinner

		ptr := unsafe.StringData(text)
		pin.Pin(ptr)
		defer pin.Unpin()

		id = objc.Msg(alloc, "initWithBytes:length:",
			uintptr(unsafe.Pointer(ptr)), uint64(len(text)))
	})

	p := PasteText{data: new(atomic.Uintptr)}
	p.data.Store(uintptr(id))

	return p
}

// take returns the data and leaves the PasteText empty.
func (p PasteText) take() objc.ID {
	if p.data == nil {
		return objc.Nil
	}

	return objc.ID(p.data.Swap(0))
}

// Copy replaces the general pasteboard's contents with the text (main
// thread) and releases it. A PasteText copies once; later calls do
// nothing.
func (p PasteText) Copy() {
	d := p.take()
	if d == objc.Nil {
		return
	}

	defer objc.Release(d)

	pb := objc.Msg(objc.Cls("NSPasteboard"), "generalPasteboard")
	objc.Msg(pb, "clearContents")
	objc.Send[bool](pb, "setData:forType:", d, objc.String("public.utf8-plain-text"))
}

// Drop releases the text without touching the pasteboard (any thread).
func (p PasteText) Drop() { objc.Release(p.take()) }
