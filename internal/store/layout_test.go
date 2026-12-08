package store

import (
	"fmt"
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

func TestLayoutPickerSources(t *testing.T) {
	want := Layout{
		Version:       LayoutVersion,
		PickerSources: map[string]bool{"jobs": false, "snapshots": true},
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

	// Empty map is omitted from the JSON.
	plain, err := EncodeLayout(Layout{Version: LayoutVersion})
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(plain), "pickerSources") {
		t.Errorf("empty pickerSources encoded: %s", plain)
	}

	// Version 1 layout decodes with no source overrides.
	v1Layout, isV1, err := DecodeLayout([]byte(`{"sidebar":"explorer"}`))
	if err != nil || !isV1 || len(v1Layout.PickerSources) != 0 {
		t.Fatalf("v1 decode = %+v, v1=%v err=%v", v1Layout, isV1, err)
	}

	// Bound check: at MaxPickerSources preserved, above capped deterministically.
	atCap := make(map[string]bool, MaxPickerSources)
	for i := range MaxPickerSources {
		atCap[fmt.Sprintf("s%02d", i)] = i%2 == 0
	}

	atCapEnc, err := EncodeLayout(Layout{Version: LayoutVersion, PickerSources: atCap})
	if err != nil {
		t.Fatal(err)
	}

	decAtCap, _, err := DecodeLayout(atCapEnc)
	if err != nil || len(decAtCap.PickerSources) != MaxPickerSources {
		t.Fatalf("at cap: len=%d err=%v, want %d", len(decAtCap.PickerSources), err, MaxPickerSources)
	}

	overCap := make(map[string]bool, MaxPickerSources+5)
	for i := range MaxPickerSources + 5 {
		overCap[fmt.Sprintf("s%02d", i)] = true
	}

	overCapEnc, err := EncodeLayout(Layout{Version: LayoutVersion, PickerSources: overCap})
	if err != nil {
		t.Fatal(err)
	}

	decOverCap, _, err := DecodeLayout(overCapEnc)
	if err != nil || len(decOverCap.PickerSources) != MaxPickerSources {
		t.Fatalf("over cap: len=%d err=%v, want %d", len(decOverCap.PickerSources), err, MaxPickerSources)
	}
}
