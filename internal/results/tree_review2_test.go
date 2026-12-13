package results

import (
	"encoding/base64"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

// TestTreeBytesPreview: a BYTES value whose base64 text passes
// MaxInspectorRunes keeps a preview and its length, not a second, larger
// copy; Value still gives all of it. A small value is unchanged
// (control).
func TestTreeBytesPreview(t *testing.T) {
	fields := []Field{{Name: "b", Type: TypeBytes}}
	big := make([]byte, 6<<20)
	big[len(big)-1] = 0xff

	var before, after runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&before)

	n := Tree(fields, []any{big})[0]

	runtime.ReadMemStats(&after)

	// Full shares the row's bytes; only the preview is new.
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 || len(n.Display) > MaxInspectorRunes+128 {
		t.Errorf("Tree allocated %d bytes and kept %d of Display for 6 MiB", grew, len(n.Display))
	}

	if n.Full != "" && unsafe.StringData(n.Full) != &big[0] {
		t.Error("Full holds a copy of the value")
	}

	if !strings.Contains(n.Display, "6291456 bytes") {
		t.Errorf("Display does not give the length: %q", n.Display[len(n.Display)-80:])
	}

	if got := n.Value(); got != base64.StdEncoding.EncodeToString(big) {
		t.Errorf("Value is %d bytes, not the whole value", len(got))
	}

	// Just under the cap: shown whole.
	under := make([]byte, MaxInspectorRunes/4*3)
	if n := Tree(fields, []any{under})[0]; n.Display != base64.StdEncoding.EncodeToString(under) || n.Value() != n.Display {
		t.Errorf("control: %d-byte value not shown whole", len(under))
	}

	if n := Tree(fields, []any{[]byte{1, 2, 3}})[0]; n.Display != "AQID" || n.Value() != "AQID" {
		t.Errorf("control: small value %+v", n)
	}
}
