//go:build darwin

package webkit

import (
	"bytes"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// A page message over the cap is dropped with a warning naming the cap,
// before its text is copied onto the main thread; one at the cap arrives
// (control). It used to copy any length.
func TestMessageOverCapIsDropped(t *testing.T) {
	const limit = 100

	var (
		got  []string
		warn bytes.Buffer
	)

	origLimit, origOut := messageLimit, messageWarnOut
	messageLimit, messageWarnOut = limit, &warn

	t.Cleanup(func() { messageLimit, messageWarnOut = origLimit, origOut })

	var dropped []uint64

	w := &WebView{opts: Options{
		MessageName: "bquitest",
		OnMessage:   func(body string) { got = append(got, body) },
		OnDropped:   func(units uint64) { dropped = append(dropped, units) },
	}}
	atCap := strings.Repeat("é", limit) // 100 UTF-16 units, 200 bytes

	onMain(t, func() {
		objc.WithPool(func() {
			w.deliver(objc.String(atCap))
			w.deliver(objc.String(atCap + "x"))
			w.deliver(objc.Number(7)) // not a string: ignored
			w.deliver(objc.Nil)
		})
	})

	if len(got) != 1 || got[0] != atCap {
		t.Fatalf("delivered %d messages, want only the one at the cap", len(got))
	}

	if len(dropped) != 1 || dropped[0] != limit+1 {
		t.Errorf("OnDropped heard %v, want one drop of %d units", dropped, limit+1)
	}

	if s := warn.String(); !strings.Contains(s, "101-unit message") || !strings.Contains(s, "100-unit cap") || !strings.Contains(s, "MaxMessageUnits") {
		t.Fatalf("warning = %q, want the dropped length and the cap", s)
	}
}

// The cap leaves room for the editor's largest message: a whole query
// file, JSON-encoded twice.
func TestMaxMessageUnitsFitsAQueryFile(t *testing.T) {
	if MaxMessageUnits < 4*store.MaxQueryBytes {
		t.Fatalf("MaxMessageUnits = %d, want at least 4 × store.MaxQueryBytes (%d)", MaxMessageUnits, 4*store.MaxQueryBytes)
	}
}
