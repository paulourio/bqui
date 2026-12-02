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
	at := lsp.Range{Start: lsp.Position{Line: 1, Character: 2}, End: lsp.Position{Line: 1, Character: 2}}

	msg, err := json.Marshal(ApplyEdits{ID: 3, Doc: "d", Candidates: []Candidate{{
		Range: at, Text: "SELECT 1", Edits: []TextEdit{{Range: at, Text: " ORDER BY x"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}

	r := `{"start":{"line":1,"character":2},"end":{"line":1,"character":2}}`
	want := `{"id":3,"doc":"d","candidates":[{"range":` + r + `,"text":"SELECT 1","edits":[{"range":` + r + `,"text":" ORDER BY x"}]}]}`

	if string(msg) != want {
		t.Errorf("applyEdits\n got %s\nwant %s", msg, want)
	}

	var a EditsApplied

	uerr := json.Unmarshal([]byte(`{"id":3,"ok":false,"reason":"it was edited after the run","candidate":-1}`), &a)
	if uerr != nil || a != (EditsApplied{ID: 3, Reason: ReasonStale, Candidate: -1}) {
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
