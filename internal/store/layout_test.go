package store

import (
	"reflect"
	"strings"
	"testing"
)

func TestLayoutStatementPanePerWindow(t *testing.T) {
	want := Layout{
		Version: LayoutVersion,
		Key:     "main",
		Windows: []WindowLayout{
			{ID: "main", Tab: "main", Statement: &StatementPane{Width: 420, Folded: true}},
			{ID: "w2", Tab: "w2", Statement: &StatementPane{Width: 280, Folded: false}},
		},
	}

	enc, err := EncodeLayout(want)
	if err != nil {
		t.Fatal(err)
	}

	got, v1, err := DecodeLayout(enc)
	if err != nil || v1 {
		t.Fatalf("DecodeLayout: v1=%v err=%v", v1, err)
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip = %+v, want %+v", got, want)
	}

	// Legacy top-level Statement decodes cleanly alongside per-window entries.
	legacy := []byte(`{"version":2,"key":"main","statement":{"width":510,"folded":true},"windows":[{"id":"main","tab":"main"}]}`)
	dec, v1, err := DecodeLayout(legacy)
	if err != nil || v1 {
		t.Fatalf("legacy DecodeLayout: v1=%v err=%v", v1, err)
	}

	if dec.Statement == nil || dec.Statement.Width != 510 || !dec.Statement.Folded {
		t.Fatalf("legacy Statement = %+v", dec.Statement)
	}

	if w, ok := dec.Window("main"); !ok || w.Statement != nil {
		t.Fatalf("legacy window = %+v, ok=%v", w, ok)
	}

	// Omitting Statement keeps the JSON compact when unset.
	plain, err := EncodeLayout(Layout{Version: LayoutVersion, Windows: []WindowLayout{{ID: "main", Tab: "main"}}})
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(plain), "statement") {
		t.Errorf("unset statement encoded: %s", plain)
	}
}
