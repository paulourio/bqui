package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/catalog"
)

func TestInfoSchemaRefreshMessage(t *testing.T) {
	ok := InfoSchemaRefreshMessage(catalog.InfoSchemaRefresh{Queries: 2, Datasets: 5, Listed: 1}, nil)
	if want := "Refreshed from INFORMATION_SCHEMA: 5 datasets answered by 2 INFORMATION_SCHEMA queries, 1 listed one by one."; ok != want {
		t.Errorf("ok = %q, want %q", ok, want)
	}

	offline := InfoSchemaRefreshMessage(catalog.InfoSchemaRefresh{}, catalog.ErrInfoSchemaRefreshOffline)
	if !strings.Contains(offline, "billing project") {
		t.Errorf("offline = %q, want the billing project hint", offline)
	}

	partial := InfoSchemaRefreshMessage(catalog.InfoSchemaRefresh{Queries: 1, Datasets: 1, Failed: 2}, errors.New("boom"))
	if !strings.HasPrefix(partial, "Refreshing from INFORMATION_SCHEMA stopped (") || !strings.Contains(partial, "2 could not be listed") {
		t.Errorf("partial = %q", partial)
	}
}
