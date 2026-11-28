package results

import "testing"

// TestGridSurvivesLineCountMismatch: line counts come from ingest
// (RecordLines) while cells come from Render. If the two ever disagree, the
// extra lines must read as blank cells, never panic on the UI thread.
func TestGridSurvivesLineCountMismatch(t *testing.T) {
	fields := []Field{{Name: "id", Type: TypeInt64}, {Name: "name", Type: TypeString}}

	// The counter claims 3 lines for each flat (1-line) row.
	overCount := func(data []byte) ([]int, error) {
		rows, err := jsonDecode(data)
		if err != nil {
			return nil, err
		}

		counts := make([]int, len(rows))
		for i := range counts {
			counts[i] = 3
		}

		return counts, nil
	}

	s, err := NewSpillStore(t.TempDir(), jsonDecode, WithLineCounter(overCount))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = s.Close() })

	g := NewGrid(fields, s)
	if err := AppendSpilled(g, s, []byte(`[[1, "a"], [2, "b"]]`)); err != nil {
		t.Fatal(err)
	}

	if _, lines, _ := g.Size(); lines != 6 {
		t.Fatalf("lines = %d, want 6 (the counter's claim)", lines)
	}

	for line := range int64(6) {
		cell, _, err := g.Cell(line, 1)
		if err != nil {
			t.Fatalf("Cell(%d): %v", line, err)
		}

		cells, _, err := g.LineCells(line, nil)
		if err != nil || len(cells) != 2 {
			t.Fatalf("LineCells(%d) = %v, %v", line, cells, err)
		}

		wantBlank := line%3 != 0
		if (cell.Kind == Blank) != wantBlank || (cells[1].Kind == Blank) != wantBlank {
			t.Errorf("line %d: Cell kind %v, LineCells kind %v, want blank=%v", line, cell.Kind, cells[1].Kind, wantBlank)
		}
	}
}
