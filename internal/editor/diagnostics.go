package editor

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/paulourio/bqlang/bqconfig"
)

// DiagnosticSeverity is an LSP 3.17 diagnostic severity level.
type DiagnosticSeverity int

// LSP diagnostic severity values, ordered from most to least severe.
const (
	SeverityError       DiagnosticSeverity = 1
	SeverityWarning     DiagnosticSeverity = 2
	SeverityInformation DiagnosticSeverity = 3
	SeverityHint        DiagnosticSeverity = 4
)

const (
	// MaxDiagnostics bounds how many decoded diagnostics Bridge keeps per
	// document for UI display.
	MaxDiagnostics = 500
	// MaxParseDiagnostics bounds how many raw diagnostics Bridge inspects per
	// publishDiagnostics frame, keeping CPU and memory bounded on huge frames.
	MaxParseDiagnostics = 4096
	// MaxDiagnosticMessageRunes bounds each diagnostic's decoded message.
	MaxDiagnosticMessageRunes = 2048
	// MaxDiagnosticCodeRunes bounds each diagnostic's rule code or source name.
	MaxDiagnosticCodeRunes = 64

	// maxDiagDocs bounds how many documents' diagnostics the bridge keeps. The
	// editor shows one document at a time (plus MRU cached models), so the
	// oldest is dropped past it.
	maxDiagDocs = 32
	// maxPartitionFilterMsgs bounds BQP001 messages forwarded per document.
	maxPartitionFilterMsgs = 8
	// maxPartitionFilterRunes bounds each BQP001 message forwarded to the UI.
	maxPartitionFilterRunes = 256
)

// Diagnostic is one bounded LSP diagnostic for a document (1-based positions).
type Diagnostic struct {
	Severity  DiagnosticSeverity
	Line      int    // 1-based start line
	Column    int    // 1-based start UTF-16 column (matches EditorPane.GoTo)
	EndLine   int    // 1-based end line
	EndColumn int    // 1-based end UTF-16 column
	Code      string // rule or error code (e.g. "BQP001", "CV04", "syntax")
	Source    string // origin (e.g. "bqls", "bqlint")
	Message   string // bounded at MaxDiagnosticMessageRunes
}

// DiagnosticList is the bounded set of LSP diagnostics last published for a URI.
type DiagnosticList struct {
	URI         string
	Diagnostics []Diagnostic // len <= MaxDiagnostics, sorted by severity then position
	Total       int          // total diagnostics published before capping
	Errors      int
	Warnings    int
	Infos       int
	Hints       int
}

// Truncated reports whether Diagnostics was cut at MaxDiagnostics.
func (l DiagnosticList) Truncated() bool { return l.Total > len(l.Diagnostics) }

// truncateRunes bounds s to maxRunes runes in a single streaming UTF-8 pass,
// appending "…" when truncated without allocating a full []rune slice.
func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}

	count := 0
	cutAt := 0

	for i := 0; i < len(s); {
		_, w := utf8.DecodeRuneInString(s[i:])
		count++

		if count == maxRunes-1 {
			cutAt = i + w
		}

		if count > maxRunes {
			return s[:cutAt] + "…"
		}

		i += w
	}

	return s
}

func decodeDiagnosticCode(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}

	var s string
	if json.Unmarshal(raw, &s) == nil {
		return truncateRunes(strings.TrimSpace(s), MaxDiagnosticCodeRunes)
	}

	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return strconv.FormatInt(n, 10)
	}

	var obj struct {
		Value json.RawMessage `json:"value"`
	}

	if json.Unmarshal(raw, &obj) == nil && len(obj.Value) > 0 {
		if json.Unmarshal(obj.Value, &s) == nil {
			return truncateRunes(strings.TrimSpace(s), MaxDiagnosticCodeRunes)
		}

		if json.Unmarshal(obj.Value, &n) == nil {
			return strconv.FormatInt(n, 10)
		}
	}

	return ""
}

func normalizeSeverity(raw int) DiagnosticSeverity {
	switch {
	case raw <= int(SeverityError):
		return SeverityError
	case raw == int(SeverityWarning):
		return SeverityWarning
	case raw == int(SeverityInformation):
		return SeverityInformation
	default:
		return SeverityHint
	}
}

type wirePosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type wireDiagnostic struct {
	Range struct {
		Start wirePosition `json:"start"`
		End   wirePosition `json:"end"`
	} `json:"range"`
	Severity int             `json:"severity"`
	Code     json.RawMessage `json:"code"`
	Source   string          `json:"source"`
	Message  string          `json:"message"`
}

func parseDiagnosticList(uri string, raw []json.RawMessage) DiagnosticList {
	out := DiagnosticList{URI: uri, Total: len(raw)}
	if len(raw) == 0 {
		return out
	}

	limit := min(len(raw), MaxParseDiagnostics)
	decoded := make([]Diagnostic, 0, min(limit, MaxDiagnostics))

	for _, item := range raw[:limit] {
		var w wireDiagnostic
		if json.Unmarshal(item, &w) != nil {
			continue
		}

		sev := normalizeSeverity(w.Severity)
		switch sev {
		case SeverityError:
			out.Errors++
		case SeverityWarning:
			out.Warnings++
		case SeverityInformation:
			out.Infos++
		case SeverityHint:
			out.Hints++
		}

		decoded = append(decoded, Diagnostic{
			Severity:  sev,
			Line:      max(w.Range.Start.Line+1, 1),
			Column:    max(w.Range.Start.Character+1, 1),
			EndLine:   max(w.Range.End.Line+1, 1),
			EndColumn: max(w.Range.End.Character+1, 1),
			Code:      decodeDiagnosticCode(w.Code),
			Source:    truncateRunes(strings.TrimSpace(w.Source), MaxDiagnosticCodeRunes),
			Message:   truncateRunes(strings.TrimSpace(w.Message), MaxDiagnosticMessageRunes),
		})
	}

	slices.SortStableFunc(decoded, func(a, b Diagnostic) int {
		if c := cmp.Compare(a.Severity, b.Severity); c != 0 {
			return c
		}

		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}

		if c := cmp.Compare(a.Column, b.Column); c != 0 {
			return c
		}

		return cmp.Compare(a.Code, b.Code)
	})

	if len(decoded) > MaxDiagnostics {
		decoded = slices.Clone(decoded[:MaxDiagnostics])
	}

	out.Diagnostics = decoded

	return out
}

// extractPartitionFilterDiagnostics returns the messages of diagnostics whose
// code is bqconfig.RuleCodeBQP001 (missing required partition filter), bounded
// in count and length.
func extractPartitionFilterDiagnostics(diags []json.RawMessage) []string {
	var out []string

	limit := min(len(diags), MaxParseDiagnostics)
	for _, item := range diags[:limit] {
		var d struct {
			Code    json.RawMessage `json:"code"`
			Message string          `json:"message"`
		}

		if json.Unmarshal(item, &d) != nil || len(d.Code) == 0 {
			continue
		}

		if decodeDiagnosticCode(d.Code) != bqconfig.RuleCodeBQP001 {
			continue
		}

		msg := strings.Join(strings.Fields(d.Message), " ")
		if msg == "" {
			msg = "Table requires a partition filter"
		}

		msg = truncateRunes(msg, maxPartitionFilterRunes)

		out = append(out, msg)
		if len(out) >= maxPartitionFilterMsgs {
			break
		}
	}

	return out
}

// diagStore keeps the diagnostics bqpls last published for each document,
// both in raw form so a code action request from the page can carry them in
// full, and in bounded decoded form for the Diagnostics tab.
//
// Monaco's LSP client echoes a diagnostic back in textDocument/codeAction
// with only its range, message and severity. bqpls finds a diagnostic's
// fixes by its code and versioned data, so without them it offers no quick
// fix. restore puts the published diagnostic back in the request.
type diagStore struct {
	mu     sync.Mutex
	docs   map[string][]json.RawMessage // by lowercased URI
	parsed map[string]DiagnosticList    // by lowercased URI
	order  []string                     // URIs, oldest first
}

func newDiagStore() *diagStore {
	return &diagStore{
		docs:   make(map[string][]json.RawMessage),
		parsed: make(map[string]DiagnosticList),
	}
}

// publish records the diagnostics of one publishDiagnostics notification.
// An empty list forgets the document.
func (s *diagStore) publish(uri string, diags []json.RawMessage) DiagnosticList {
	key := strings.ToLower(uri)
	parsed := parseDiagnosticList(uri, diags)

	keptRaw := diags
	if len(keptRaw) > MaxParseDiagnostics {
		keptRaw = slices.Clone(keptRaw[:MaxParseDiagnostics])
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.docs[key]; ok {
		s.drop(key)
	}

	if len(diags) == 0 {
		return parsed
	}

	for len(s.order) >= maxDiagDocs {
		s.drop(s.order[0])
	}

	s.docs[key] = keptRaw
	s.parsed[key] = parsed
	s.order = append(s.order, key)

	return parsed
}

// list returns a copy of the bounded diagnostics cached for uri.
func (s *diagStore) list(uri string) DiagnosticList {
	key := strings.ToLower(uri)

	s.mu.Lock()
	l, ok := s.parsed[key]
	s.mu.Unlock()

	if !ok {
		return DiagnosticList{URI: uri}
	}

	l.Diagnostics = slices.Clone(l.Diagnostics)

	return l
}

// dropURI forgets any cached diagnostics for uri (e.g. on textDocument/didClose).
func (s *diagStore) dropURI(uri string) {
	key := strings.ToLower(uri)

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.docs[key]; ok {
		s.drop(key)
	}
}

func (s *diagStore) drop(uri string) {
	delete(s.docs, uri)
	delete(s.parsed, uri)

	for i, u := range s.order {
		if u == uri {
			s.order = append(s.order[:i], s.order[i+1:]...)

			break
		}
	}
}

// LSP methods diagStore inspects on outgoing page frames.
var (
	codeActionMethod = []byte(`"textDocument/codeAction"`)
	didCloseMethod   = []byte(`"textDocument/didClose"`)
)

// observeDidClose drops cached diagnostics when the page closes a model.
func (s *diagStore) observeDidClose(body []byte) {
	if !bytes.Contains(body, didCloseMethod) {
		return
	}

	var msg struct {
		Method string `json:"method"`
		Params struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
		} `json:"params"`
	}

	if json.Unmarshal(body, &msg) == nil && msg.Method == "textDocument/didClose" && msg.Params.TextDocument.URI != "" {
		s.dropURI(msg.Params.TextDocument.URI)
	}
}

// restore returns body with every code-less diagnostic in a
// textDocument/codeAction request replaced by the published diagnostic
// with the same range and message. Any other message, or a request with
// nothing to restore, is returned unchanged.
func (s *diagStore) restore(body []byte) []byte {
	s.observeDidClose(body)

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
	var d struct {
		Range struct {
			Start wirePosition `json:"start"`
			End   wirePosition `json:"end"`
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
