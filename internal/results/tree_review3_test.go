package results

import (
	"runtime"
	"testing"
	"unsafe"
)

// TestValueNodeSize: the long-BYTES preview adds no field to ValueNode
// (its bytes ride in Full), so trees of any value cost what they did:
// five strings, a bool and the children.
func TestValueNodeSize(t *testing.T) {
	const want = 5*unsafe.Sizeof("") + unsafe.Sizeof(uintptr(0)) + unsafe.Sizeof([]ValueNode(nil))
	if got := unsafe.Sizeof(ValueNode{}); got > want {
		t.Errorf("ValueNode is %d bytes, want at most %d", got, want)
	}
}

// TestValuesSizeLongBytes: sizing a tree with a long BYTES value, or
// cutting its text before that value, does not base64-encode it; the size
// still matches the text (control).
func TestValuesSizeLongBytes(t *testing.T) {
	tree := Tree([]Field{{Name: "b", Type: TypeBytes}}, []any{make([]byte, 6<<20)})

	var before, after runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&before)

	size := ValuesSize(tree)
	_, cut := ValuesText(tree, 1024)

	runtime.ReadMemStats(&after)

	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 {
		t.Errorf("ValuesSize and a cut ValuesText allocated %d bytes", grew)
	}

	if !cut {
		t.Error("ValuesText under 1 KiB did not cut")
	}

	if text, _ := ValuesText(tree, size); len(text) != size {
		t.Errorf("control: ValuesSize = %d, text is %d bytes", size, len(text))
	}
}
