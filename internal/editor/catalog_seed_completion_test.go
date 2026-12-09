package editor

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/paulourio/bqlang/catalog"
)

// completionLabels sends a completion request for text at the end of its
// first line and returns the labels the server answered with.
func completionLabels(t *testing.T, h *harness, text string, character int) []string {
	t.Helper()

	h.open(t, text)

	const id = "42"

	h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "id": 42, "method": "textDocument/completion", "params": map[string]any{
		"textDocument": map[string]any{"uri": testURI}, "position": map[string]any{"line": 0, "character": character},
	}}))

	resp := h.page.waitLSP(t, func(m rpcMessage) bool { return string(m.ID) == id })
	if resp.Error != nil {
		t.Fatalf("completion error: %+v", resp.Error)
	}

	var list struct {
		Items []struct {
			Label string `json:"label"`
		} `json:"items"`
	}
	if err := json.Unmarshal(resp.Result, &list); err != nil {
		t.Fatalf("completion result %s: %v", resp.Result, err)
	}

	labels := make([]string, 0, len(list.Items))
	for _, it := range list.Items {
		labels = append(labels, it.Label)
	}

	return labels
}

// A table listing handed to the shared store (what the explorer does when
// a dataset expands) must complete on an open editor that shares it:
// views included, the other datasets left out.
func TestSeededCatalogCompletesInEditor(t *testing.T) {
	stores := NewSharedStores(nil)
	h := newHarnessWithStores(t, stores)
	h.initialize(t)

	stores.PutTableList("p", "d", []catalog.TableSummary{
		{Ref: catalog.TableRef{Project: "p", Dataset: "d", Table: "v1"}, Type: catalog.TableTypeView},
		{Ref: catalog.TableRef{Project: "p", Dataset: "d", Table: "t1"}, Type: catalog.TableTypeTable},
	})
	stores.PutTableList("p", "other", []catalog.TableSummary{
		{Ref: catalog.TableRef{Project: "p", Dataset: "other", Table: "x1"}, Type: catalog.TableTypeTable},
	})

	labels := completionLabels(t, h, "SELECT a FROM d.", len("SELECT a FROM d."))

	if !slices.Contains(labels, "v1") || !slices.Contains(labels, "t1") {
		t.Errorf("completion after d. = %v, want the seeded view v1 and table t1", labels)
	}

	if slices.Contains(labels, "x1") {
		t.Errorf("completion after d. = %v, must not list tables of dataset other", labels)
	}
}

// bqui re-sends bqls its options when the login-shell PATH resolves after
// launch (gcloud_path changes). bqls then builds a store of its own for
// the new options, so a listing seeded into the shared coordinator must
// still complete in that editor.
func TestSeededCatalogCompletesAfterOptionsChange(t *testing.T) {
	stores := NewSharedStores(nil)
	h := newHarnessWithStores(t, stores)
	h.initialize(t)

	if err := h.b.Notify("workspace/didChangeConfiguration", map[string]any{"settings": map[string]any{"bqpls": map[string]any{
		"default_project": "p", "bigquery_api_enabled": false, "gcloud_path": "/opt/gcloud/bin/gcloud",
	}}}); err != nil {
		t.Fatal(err)
	}

	stores.PutTableList("p", "d", []catalog.TableSummary{
		{Ref: catalog.TableRef{Project: "p", Dataset: "d", Table: "v1"}, Type: catalog.TableTypeView},
	})

	labels := completionLabels(t, h, "SELECT a FROM d.", len("SELECT a FROM d."))
	if !slices.Contains(labels, "v1") {
		t.Errorf("completion after d. = %v, want the seeded view v1", labels)
	}
}
