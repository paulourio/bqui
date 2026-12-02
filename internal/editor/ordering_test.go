package editor

import (
	"encoding/json"
	"strconv"
	"testing"
)

// TestSemanticTokensBeforeEdit sends what Monaco sends when a new query
// opens and text is inserted at once: a tokens request for the empty
// document, then the insert before the reply. The reply must describe the
// empty document Monaco asked about. bqls before bqlang v1.13.1 applied
// the insert first; Monaco then shifted the tokens past the end of the
// line and logged "Invalid Semantic Tokens Data" (the editor-console smoke
// check).
func TestSemanticTokensBeforeEdit(t *testing.T) {
	h := newHarness(t)
	h.initialize(t)
	h.open(t, "")

	for i := range 20 {
		id := 500 + i
		h.b.Receive(lspMsg(t, map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "textDocument/semanticTokens/full",
			"params": map[string]any{"textDocument": map[string]any{"uri": testURI}},
		}))
		h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "method": "textDocument/didChange", "params": map[string]any{
			"textDocument": map[string]any{"uri": testURI, "version": 2 + 2*i},
			"contentChanges": []any{map[string]any{
				"range": map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 0}},
				"text":  "SELECT 2 AS second",
			}},
		}}))

		m := h.page.waitLSP(t, func(m rpcMessage) bool { return m.Method == "" && string(m.ID) == strconv.Itoa(id) })

		var r struct {
			Data []uint32 `json:"data"`
		}

		_ = json.Unmarshal(m.Result, &r)

		if len(r.Data) != 0 {
			t.Fatalf("round %d: the reply for the empty document holds %d tokens: the insert sent after the request was applied first", i, len(r.Data)/5)
		}

		// Back to empty for the next round, once bqls has the insert.
		h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "method": "textDocument/didChange", "params": map[string]any{
			"textDocument":   map[string]any{"uri": testURI, "version": 3 + 2*i},
			"contentChanges": []any{map[string]any{"text": ""}},
		}}))
	}
}
