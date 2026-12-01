package editor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/paulourio/bqlang/bqconfig"
)

const (
	// maxDiagDocs bounds how many documents' diagnostics the bridge keeps. The
	// editor shows one document at a time, so the oldest is dropped past it.
	maxDiagDocs = 32
	// maxPartitionFilterMsgs bounds BQP001 messages forwarded per document.
	maxPartitionFilterMsgs = 8
	// maxPartitionFilterRunes bounds each BQP001 message forwarded to the UI.
	maxPartitionFilterRunes = 256
)

// extractPartitionFilterDiagnostics returns the messages of diagnostics whose
// code is bqconfig.RuleCodeBQP001 (missing required partition filter), bounded
// in count and length.
func extractPartitionFilterDiagnostics(diags []json.RawMessage) []string {
	var out []string

	for _, raw := range diags {
		var d struct {
			Code    json.RawMessage `json:"code"`
			Message string          `json:"message"`
		}

		if json.Unmarshal(raw, &d) != nil || len(d.Code) == 0 {
			continue
		}

		var code string
		if json.Unmarshal(d.Code, &code) != nil || code != bqconfig.RuleCodeBQP001 {
			continue
		}

		msg := strings.Join(strings.Fields(d.Message), " ")
		if msg == "" {
			msg = "Table requires a partition filter"
		}

		if runes := []rune(msg); len(runes) > maxPartitionFilterRunes {
			msg = string(runes[:maxPartitionFilterRunes-1]) + "…"
		}

		out = append(out, msg)
		if len(out) >= maxPartitionFilterMsgs {
			break
		}
	}

	return out
}

// diagStore keeps the diagnostics bqpls last published for each document,
// so that a code action request from the page can carry them in full.
//
// Monaco's LSP client echoes a diagnostic back in textDocument/codeAction
// with only its range, message and severity. bqpls finds a diagnostic's
// fixes by its code and versioned data, so without them it offers no quick
// fix. restore puts the published diagnostic back in the request.
type diagStore struct {
	mu    sync.Mutex
	docs  map[string][]json.RawMessage // by lowercased URI
	order []string                     // URIs, oldest first
}

func newDiagStore() *diagStore { return &diagStore{docs: make(map[string][]json.RawMessage)} }

// publish records the diagnostics of one publishDiagnostics notification.
// An empty list forgets the document.
func (s *diagStore) publish(uri string, diags []json.RawMessage) {
	uri = strings.ToLower(uri)

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.docs[uri]; ok {
		s.drop(uri)
	}

	if len(diags) == 0 {
		return
	}

	for len(s.order) >= maxDiagDocs {
		s.drop(s.order[0])
	}

	s.docs[uri] = diags
	s.order = append(s.order, uri)
}

func (s *diagStore) drop(uri string) {
	delete(s.docs, uri)

	for i, u := range s.order {
		if u == uri {
			s.order = append(s.order[:i], s.order[i+1:]...)

			break
		}
	}
}

// codeActionMethod marks the frames restore needs to look at.
var codeActionMethod = []byte(`"textDocument/codeAction"`)

// restore returns body with every code-less diagnostic in a
// textDocument/codeAction request replaced by the published diagnostic
// with the same range and message. Any other message, or a request with
// nothing to restore, is returned unchanged.
func (s *diagStore) restore(body []byte) []byte {
	if !bytes.Contains(body, codeActionMethod) {
		return body
	}

	var msg map[string]json.RawMessage
	if json.Unmarshal(body, &msg) != nil || string(msg["method"]) != string(codeActionMethod) {
		return body
	}

	var params map[string]json.RawMessage
	if json.Unmarshal(msg["params"], &params) != nil {
		return body
	}

	var doc struct {
		URI string `json:"uri"`
	}

	var cx map[string]json.RawMessage

	var diags []json.RawMessage
	if json.Unmarshal(params["textDocument"], &doc) != nil || json.Unmarshal(params["context"], &cx) != nil ||
		json.Unmarshal(cx["diagnostics"], &diags) != nil || len(diags) == 0 {
		return body
	}

	index := s.index(doc.URI)
	if len(index) == 0 {
		return body
	}

	changed := false

	for i, d := range diags {
		key, hasCode, ok := diagKey(d)
		if !ok || hasCode {
			continue
		}

		if full, ok := index[key]; ok {
			diags[i] = full
			changed = true
		}
	}

	if !changed {
		return body
	}

	var err error

	if cx["diagnostics"], err = json.Marshal(diags); err != nil {
		return body
	}

	if params["context"], err = json.Marshal(cx); err != nil {
		return body
	}

	if msg["params"], err = json.Marshal(params); err != nil {
		return body
	}

	out, err := json.Marshal(msg)
	if err != nil {
		return body
	}

	return out
}

// index maps the range and message of each diagnostic published for uri to
// the diagnostic.
func (s *diagStore) index(uri string) map[string]json.RawMessage {
	s.mu.Lock()
	diags := s.docs[strings.ToLower(uri)]
	s.mu.Unlock()

	index := make(map[string]json.RawMessage, len(diags))

	for _, d := range diags {
		if key, _, ok := diagKey(d); ok {
			if _, dup := index[key]; !dup {
				index[key] = d
			}
		}
	}

	return index
}

// diagKey identifies a diagnostic by its range and message, and reports
// whether it carries a code.
func diagKey(raw json.RawMessage) (key string, hasCode, ok bool) {
	type pos struct {
		Line      int `json:"line"`
		Character int `json:"character"`
	}

	var d struct {
		Range struct {
			Start pos `json:"start"`
			End   pos `json:"end"`
		} `json:"range"`
		Message string          `json:"message"`
		Code    json.RawMessage `json:"code"`
	}

	if json.Unmarshal(raw, &d) != nil {
		return "", false, false
	}

	r := d.Range
	key = fmt.Sprintf("%d:%d-%d:%d|%s", r.Start.Line, r.Start.Character, r.End.Line, r.End.Character, d.Message)

	return key, len(d.Code) > 0 && string(d.Code) != "null", true
}
