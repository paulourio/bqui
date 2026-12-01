package editor

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/lsp"
)

// TestApplyEditsMessages: the messages carry the shapes the page reads
// (bqui-editor.js applyEdits), and the page gives the reasons named here.
func TestApplyEditsMessages(t *testing.T) {
	msg, err := json.Marshal(ApplyEdits{ID: 3, Doc: "d", Version: 7, Edits: []TextEdit{{
		Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 2}, End: lsp.Position{Line: 1, Character: 2}}, Text: " ORDER BY x",
	}}})
	if err != nil {
		t.Fatal(err)
	}

	want := `{"id":3,"doc":"d","version":7,"edits":[{"range":{"start":{"line":1,"character":2},"end":{"line":1,"character":2}},"text":" ORDER BY x"}]}`
	if string(msg) != want {
		t.Errorf("applyEdits\n got %s\nwant %s", msg, want)
	}

	var a EditsApplied
	uerr := json.Unmarshal([]byte(`{"id":3,"ok":false,"reason":"it was edited after the run","version":8}`), &a)
	if uerr != nil || a != (EditsApplied{ID: 3, Reason: ReasonStale, Version: 8}) {
		t.Errorf("editsApplied %+v %v", a, uerr)
	}

	js, err := web.ReadFile("web/bqui-editor.js")
	if err != nil {
		t.Fatal(err)
	}

	for _, s := range []string{"case 'applyEdits'", "app('editsApplied'", ReasonOtherDoc, ReasonStale, ReasonReadOnly} {
		if !strings.Contains(string(js), s) {
			t.Errorf("bqui-editor.js lacks %q", s)
		}
	}
}
