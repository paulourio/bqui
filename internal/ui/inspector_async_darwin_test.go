package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/results"
)

// heavyRow is a row whose value tree has ~200k nodes (an array of 40k
// five-field structs), costly to build on the main thread.
func heavyRow() ([]results.Field, []any) {
	fields := []results.Field{{Name: "items", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
		{Name: "a", Type: results.TypeString},
		{Name: "b", Type: results.TypeString},
		{Name: "c", Type: results.TypeString},
		{Name: "d", Type: results.TypeString},
		{Name: "e", Type: results.TypeString},
	}}}

	items := make([]any, 40_000)
	for i := range items {
		items[i] = []any{"aaaaaaaa", "bbbbbbbb", "cccccccc", "dddddddd", "eeeeeeee"}
	}

	return fields, []any{items}
}

// A heavy row's tree is built off the main thread; a later row wins over
// a build still in flight.
func TestInspectorBuildsHeavyTreeOffMain(t *testing.T) {
	fields, row := heavyRow()
	if !results.HeavyTree(fields, row, inspectorHeavyNodes) {
		t.Fatal("fixture is not heavy")
	}

	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
	})

	var took time.Duration

	// Focus an item inside results.MaxTreeNodes (50,000) while keeping the
	// 40,000-item fixture heavy (> inspectorHeavyNodes = 20,000).
	const focusPath = "items[4000].e"

	onMain(t, func() {
		start := time.Now()
		p.ShowRow(fields, row, 0, focusPath)
		took = time.Since(start)
	})

	if took > 50*time.Millisecond {
		t.Errorf("ShowRow blocked the main thread for %v", took)
	}

	deadline := time.Now().Add(20 * time.Second)

	for {
		var path string

		onMain(t, func() { _, path = p.ValueRows() })

		if path == focusPath {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("heavy tree never shown (selected %q)", path)
		}

		time.Sleep(10 * time.Millisecond)
	}

	// Superseded: a heavy build, then a small row before it finishes.
	small := []results.Field{{Name: "id", Type: results.TypeInt64}}

	onMain(t, func() {
		p.ShowRow(fields, row, 1, "items[0].a")
		p.ShowRow(small, []any{int64(7)}, 2, "id")
	})

	time.Sleep(2 * time.Second) // let the heavy build finish and post

	onMain(t, func() {
		if _, path := p.ValueRows(); path != "id" {
			t.Errorf("after a later small row, selected %q, want id", path)
		}
	})
}
