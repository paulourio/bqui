package results

import (
	"runtime"
	"testing"
)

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
