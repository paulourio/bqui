package app

import (
	"errors"
	"fmt"

	"github.com/paulourio/bqlang/catalog"
)

// InfoSchemaRefreshMessage describes a refresh from INFORMATION_SCHEMA for
// the status bar. A refresh that failed before any query ran says why; one
// that ran says what it loaded and, if it stopped, why.
func InfoSchemaRefreshMessage(st catalog.InfoSchemaRefresh, err error) string {
	if errors.Is(err, catalog.ErrInfoSchemaRefreshOffline) {
		return "Refreshing from INFORMATION_SCHEMA needs the BigQuery API and a billing project."
	}

	counts := fmt.Sprintf("%d datasets answered by %d INFORMATION_SCHEMA queries, %d listed one by one",
		st.Datasets, st.Queries, st.Listed)

	if st.Failed > 0 {
		counts += fmt.Sprintf(", %d could not be listed", st.Failed)
	}

	if err != nil {
		return "Refreshing from INFORMATION_SCHEMA stopped (" + counts + "): " + Explain(err).Detail
	}

	return "Refreshed from INFORMATION_SCHEMA: " + counts + "."
}
