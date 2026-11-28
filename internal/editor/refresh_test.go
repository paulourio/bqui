package editor

import (
	"context"
	"testing"
)

func TestBridgeRefreshMetadata(t *testing.T) {
	h := newHarness(t)
	h.initialize(t)
	h.open(t, "SELECT x FROM `p.d.t`;\n")

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()

	for _, ref := range []string{"p.d.t", "bigquery-public-data.samples.shakespeare"} {
		if _, err := h.b.RefreshTable(ctx, ref); err != nil {
			t.Fatalf("RefreshTable(%s) = %v", ref, err)
		}
	}

	// Control: an incomplete reference is refused, not silently accepted.
	if _, err := h.b.RefreshTable(ctx, "t"); err == nil {
		t.Fatal("RefreshTable(t) accepted a reference without a dataset")
	}

	if _, err := h.b.RefreshCatalog(ctx); err != nil {
		t.Fatalf("RefreshCatalog = %v", err)
	}
}
