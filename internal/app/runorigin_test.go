package app

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/store"
)

func TestFindRunOrigin(t *testing.T) {
	sql := "SELECT 1;\nSELECT 2"

	for _, tc := range []struct {
		name, doc string
		want      RunOrigin
		ok        bool
	}{
		{"unique", "\n\n" + sql + "\n", RunOrigin{Line: 2}, true},
		{"after a tab and UTF-16 text", "-- 𝄞\n\t" + sql, RunOrigin{Line: 1, Character: 1}, true},
		{"mid-line", "x 😀 " + sql, RunOrigin{Character: 5}, true},
		{"twice", sql + "\n" + sql, RunOrigin{}, false},
		{"none", "SELECT 3", RunOrigin{}, false},
	} {
		got, ok := FindRunOrigin(tc.doc, sql)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: %+v %v, want %+v %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}

	if _, ok := FindRunOrigin("SELECT 1", ""); ok {
		t.Error("empty SQL found")
	}

	// The document bound, with a control just under it.
	for _, n := range []int{store.MaxQueryBytes, store.MaxQueryBytes + 1} {
		doc := strings.Repeat(" ", n-len(sql)) + sql
		if _, ok := FindRunOrigin(doc, sql); ok != (n <= store.MaxQueryBytes) {
			t.Errorf("doc of %d bytes: found %v", n, ok)
		}
	}
}
