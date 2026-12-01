package app

import "testing"

func TestSortEditsQuery(t *testing.T) {
	ui := func(v any) map[string]any { return map[string]any{"results": map[string]any{"sort_edits_query": v}} }

	for in, want := range map[any]string{"always": SortEditsAlways, "sort-jobs": SortEditsJobs, "never": SortEditsNever, "sometimes": SortEditsAlways, 3: SortEditsAlways} {
		if got := SortEditsQuery(ui(in)); got != want {
			t.Errorf("%v: %q, want %q", in, got, want)
		}
	}

	if got := SortEditsQuery(nil); got != SortEditsAlways {
		t.Errorf("default %q", got)
	}

	if _, _, warning := SpillLimit(ui("sometimes")); warning == "" {
		t.Error("an invalid value gives no warning")
	}
}
