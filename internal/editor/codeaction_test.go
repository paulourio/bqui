package editor

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// monacoCaps are the client capabilities Monaco 0.57's built-in LSP client
// sends for code actions and diagnostics.
func monacoCaps() map[string]any {
	return map[string]any{"textDocument": map[string]any{
		"codeAction": map[string]any{
			"dynamicRegistration": true,
			"codeActionLiteralSupport": map[string]any{"codeActionKind": map[string]any{
				"valueSet": []string{"", "quickfix", "refactor", "refactor.extract", "refactor.inline", "refactor.rewrite", "source", "source.organizeImports", "source.fixAll"},
			}},
			"isPreferredSupport": true, "disabledSupport": true, "dataSupport": true,
			"resolveSupport": map[string]any{"properties": []string{"edit"}},
		},
		"publishDiagnostics": map[string]any{
			"relatedInformation": true, "versionSupport": true, "codeDescriptionSupport": true, "dataSupport": true,
		},
	}}
}

type wireDiag struct {
	Range    json.RawMessage `json:"range"`
	Message  string          `json:"message"`
	Severity int             `json:"severity"`
	Code     json.RawMessage `json:"code"`
}

type wireAction struct {
	Title string          `json:"title"`
	Kind  string          `json:"kind"`
	Edit  json.RawMessage `json:"edit"`
	Data  json.RawMessage `json:"data"`
}

// cv04SQL has one CV04 finding (COUNT(1)), whose fix is safe.
const cv04SQL = "SELECT COUNT(1) AS n FROM UNNEST([1]) AS x;\n"

// TestBridgeRestoresDiagnosticCodes sends a code action request shaped as
// Monaco's client sends it: diagnostics without code or data.
func TestBridgeRestoresDiagnosticCodes(t *testing.T) {
	h := newHarness(t)
	h.initializeWith(t, monacoCaps())
	h.open(t, cv04SQL)

	var cv04 wireDiag

	h.page.waitLSP(t, func(m rpcMessage) bool {
		if m.Method != "textDocument/publishDiagnostics" {
			return false
		}

		var p struct {
			Diagnostics []wireDiag `json:"diagnostics"`
		}

		_ = json.Unmarshal(m.Params, &p)

		for _, d := range p.Diagnostics {
			if string(d.Code) == `"CV04"` {
				cv04 = d

				return true
			}
		}

		return false
	})

	echoed := map[string]any{"range": cv04.Range, "message": cv04.Message, "severity": cv04.Severity}
	h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "textDocument/codeAction", "params": map[string]any{
		"textDocument": map[string]any{"uri": testURI}, "range": cv04.Range,
		"context": map[string]any{"diagnostics": []any{echoed}, "triggerKind": 1},
	}}))

	res := h.page.waitLSP(t, func(m rpcMessage) bool { return string(m.ID) == "3" })

	var actions []wireAction
	if err := json.Unmarshal(res.Result, &actions); err != nil {
		t.Fatalf("codeAction = %v / %s", res.Error, res.Result)
	}

	var quick, disable, fixAll *wireAction

	for i, a := range actions {
		switch {
		case a.Kind == "quickfix" && strings.HasPrefix(a.Title, "CV04:"):
			quick = &actions[i]
		case a.Kind == "quickfix" && a.Title == "Disable CV04 for this line":
			disable = &actions[i]
		case a.Kind == "source.fixAll.bqpls":
			fixAll = &actions[i]
		}
	}

	if quick == nil || !strings.Contains(string(quick.Edit), `"newText":"*"`) || disable == nil {
		t.Fatalf("quick fixes missing for a code-less diagnostic: %s", res.Result)
	}

	if fixAll == nil || len(fixAll.Data) == 0 {
		t.Fatalf("no resolvable fix-all action: %s", res.Result)
	}

	h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "codeAction/resolve", "params": fixAll}))

	resolved := h.page.waitLSP(t, func(m rpcMessage) bool { return string(m.ID) == "4" })
	if !strings.Contains(string(resolved.Result), `"newText":"*"`) {
		t.Fatalf("resolved fix-all = %v / %s", resolved.Error, resolved.Result)
	}
}

func codeActionBody(uri string, diags ...string) []byte {
	return fmt.Appendf(nil, `{"jsonrpc":"2.0","id":7,"method":"textDocument/codeAction","params":{"textDocument":{"uri":%q},`+
		`"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"context":{"diagnostics":[%s]}}}`,
		uri, strings.Join(diags, ","))
}

const (
	bareDiag = `{"range":{"start":{"line":0,"character":7},"end":{"line":0,"character":15}},"message":"m","severity":2}`
	fullDiag = `{"range":{"start":{"line":0,"character":7},"end":{"line":0,"character":15}},"message":"m","severity":2,"code":"CV04","data":{"v":1}}`
)

func TestDiagStoreRestore(t *testing.T) {
	s := newDiagStore()
	s.publish("FILE:///a.sql", []json.RawMessage{json.RawMessage(fullDiag)})

	if out := string(s.restore(codeActionBody("file:///a.sql", bareDiag))); !strings.Contains(out, `"code":"CV04"`) || !strings.Contains(out, `"data":{"v":1}`) {
		t.Fatalf("not restored: %s", out)
	}

	// Controls: each returns the request unchanged.
	other := `{"range":{"start":{"line":0,"character":7},"end":{"line":0,"character":15}},"message":"other","severity":2}`
	withCode := strings.Replace(bareDiag, `"severity":2`, `"severity":2,"code":"X1"`, 1)

	for name, body := range map[string][]byte{
		"different message": codeActionBody("file:///a.sql", other),
		"already has code":  codeActionBody("file:///a.sql", withCode),
		"unknown document":  codeActionBody("file:///b.sql", bareDiag),
		"other method":      []byte(`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{}}`),
	} {
		if out := s.restore(body); string(out) != string(body) {
			t.Errorf("%s: changed to %s", name, out)
		}
	}

	s.publish("file:///a.sql", nil)

	if out := s.restore(codeActionBody("file:///a.sql", bareDiag)); strings.Contains(string(out), "CV04") {
		t.Fatalf("an empty publish did not forget the document: %s", out)
	}
}

func TestDiagStoreBound(t *testing.T) {
	s := newDiagStore()
	uri := func(i int) string { return fmt.Sprintf("file:///q%d.sql", i) }
	restored := func(i int) bool {
		return strings.Contains(string(s.restore(codeActionBody(uri(i), bareDiag))), "CV04")
	}

	for i := range maxDiagDocs {
		s.publish(uri(i), []json.RawMessage{json.RawMessage(fullDiag)})
	}

	// At the bound every document is kept.
	if !restored(0) || !restored(maxDiagDocs-1) {
		t.Fatal("documents dropped at the bound")
	}

	s.publish(uri(maxDiagDocs), []json.RawMessage{json.RawMessage(fullDiag)})

	if restored(0) || !restored(1) || !restored(maxDiagDocs) || len(s.docs) != maxDiagDocs {
		t.Fatalf("past the bound: oldest kept=%v, docs=%d", restored(0), len(s.docs))
	}
}
