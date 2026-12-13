package results

import (
	"runtime"
	"strings"
	"testing"
)

// TestRowJSONLineInvalidUTF8Bound: a large JSON value with invalid UTF-8
// costs RowJSONLine about the head, not copies of the value; the head
// still matches AppendRowJSON. A valid value costs the same (control).
func TestRowJSONLineInvalidUTF8Bound(t *testing.T) {
	fields := []Field{{Name: "j", Type: TypeJSON}}

	for _, bad := range []string{"\xff", "é"} {
		row := []any{`{"k": "` + strings.Repeat("a"+bad, 4<<20) + `"}`}

		var before, after runtime.MemStats

		runtime.GC()
		runtime.ReadMemStats(&before)

		head, more := RowJSONLine(fields, row, 100)

		runtime.ReadMemStats(&after)

		if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 {
			t.Errorf("%q: RowJSONLine allocated %d bytes for a 100-rune head", bad, grew)
		}

		full := []rune(string(AppendRowJSON(nil, fields, row)))
		if string(head) != string(full[:100]) || more != int64(len(full)-100) {
			t.Errorf("%q: head %q more %d, want %q and %d", bad, head, more, string(full[:100]), len(full)-100)
		}
	}
}
