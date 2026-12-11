package app

import (
	"context"

	"github.com/paulourio/bqui/internal/store"
)

// QueryLabels reads the header labels of the saved queries in t, for the
// sidebar's l:. It reads each file's header only, within
// store.DefaultFindLimits.MaxBytes in all; a query past that budget, or
// whose header cannot be read, has no labels, and cut reports the budget
// was reached. Queries without labels are left out of the map. It does
// I/O: run it off the main thread.
func QueryLabels(ctx context.Context, t store.Tree) (labels map[string]map[string]string, cut bool) {
	return queryLabels(ctx, t, store.DefaultFindLimits.MaxBytes)
}

func queryLabels(ctx context.Context, t store.Tree, remaining int64) (labels map[string]map[string]string, cut bool) {
	t.WalkQueries(func(q store.Query) bool {
		if ctx.Err() != nil {
			return false
		}

		if remaining <= 0 {
			cut = true

			return false
		}

		meta, _, used, err := store.ReadPickerQuery(q.Path, remaining, true)
		remaining -= used

		if err == nil && len(meta.Labels) > 0 {
			if labels == nil {
				labels = make(map[string]map[string]string)
			}

			labels[q.Path] = meta.Labels
		}

		return true
	})

	return labels, cut
}
