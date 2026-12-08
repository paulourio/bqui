package editor

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func rawDiagJSON(t *testing.T, line, col, sev int, code any, source, msg string) json.RawMessage {
	t.Helper()

	m := map[string]any{
		"range": map[string]any{
			"start": map[string]int{"line": line, "character": col},
			"end":   map[string]int{"line": line, "character": col + 3},
		},
		"severity": sev,
		"source":   source,
		"message":  msg,
	}
	if code != nil {
		m["code"] = code
	}

	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func TestDiagStoreBoundsAndControls(t *testing.T) {
	store := newDiagStore()
	const uri = "file:///Users/Test/Query.sql"

	// Control just under MaxDiagnostics: all 500 kept, Truncated() == false.
	under := make([]json.RawMessage, MaxDiagnostics)
	for i := range under {
		under[i] = rawDiagJSON(t, i, 0, int(SeverityWarning), "CV04", "bqlint", fmt.Sprintf("warn %d", i))
	}

	gotUnder := store.publish(uri, under)
	if len(gotUnder.Diagnostics) != MaxDiagnostics || gotUnder.Total != MaxDiagnostics || gotUnder.Truncated() {
		t.Fatalf("under bound: len=%d total=%d truncated=%v", len(gotUnder.Diagnostics), gotUnder.Total, gotUnder.Truncated())
	}

	// Crossing MaxDiagnostics: 550 hints + 2 errors near the end. Errors must
	// sort ahead of hints and survive the 500-item cut.
	over := make([]json.RawMessage, MaxDiagnostics+52)
	for i := range MaxDiagnostics + 50 {
		over[i] = rawDiagJSON(t, i, 1, int(SeverityHint), "AL01", "bqlint", "alias hint")
	}

	over[MaxDiagnostics+50] = rawDiagJSON(t, 520, 4, int(SeverityError), "syntax", "bqls", "Expected ')'")
	over[MaxDiagnostics+51] = rawDiagJSON(t, 12, 8, int(SeverityError), map[string]any{"value": "BQP001"}, "bqls", "Missing partition filter")

	gotOver := store.publish(uri, over)
	if len(gotOver.Diagnostics) != MaxDiagnostics || gotOver.Total != MaxDiagnostics+52 || !gotOver.Truncated() {
		t.Fatalf("over bound: len=%d total=%d truncated=%v", len(gotOver.Diagnostics), gotOver.Total, gotOver.Truncated())
	}

	if gotOver.Errors != 2 || gotOver.Hints != MaxDiagnostics+50 {
		t.Fatalf("counts: errors=%d hints=%d", gotOver.Errors, gotOver.Hints)
	}

	// Errors are sorted first by line (1-based: 12+1=13, 520+1=521).
	first, second := gotOver.Diagnostics[0], gotOver.Diagnostics[1]
	if first.Severity != SeverityError || first.Line != 13 || first.Column != 9 || first.Code != "BQP001" {
		t.Fatalf("first diagnostic = %+v", first)
	}

	if second.Severity != SeverityError || second.Line != 521 || second.Column != 5 || second.Code != "syntax" {
		t.Fatalf("second diagnostic = %+v", second)
	}

	// Case-insensitive lookup and defensive copy.
	cached := store.list("file:///users/test/query.sql")
	if len(cached.Diagnostics) != MaxDiagnostics || cached.Total != MaxDiagnostics+52 {
		t.Fatalf("cached = len %d total %d", len(cached.Diagnostics), cached.Total)
	}

	cached.Diagnostics[0].Message = "mutated"
	if store.list(uri).Diagnostics[0].Message == "mutated" {
		t.Fatal("list returned aliased Diagnostics slice")
	}

	// didClose drops the cached document.
	store.restore([]byte(`{"jsonrpc":"2.0","method":"textDocument/didClose","params":{"textDocument":{"uri":"file:///users/test/query.sql"}}}`))
	if after := store.list(uri); len(after.Diagnostics) != 0 || after.Total != 0 {
		t.Fatalf("after didClose: %+v", after)
	}
}

func TestTruncateMessageAndCodeBounds(t *testing.T) {
	// Multi-byte runes ("α" is 2 bytes) verify rune-accurate streaming truncation.
	exactMsg := strings.Repeat("α", MaxDiagnosticMessageRunes)
	overMsg := strings.Repeat("α", MaxDiagnosticMessageRunes+25)
	exactCode := strings.Repeat("C", MaxDiagnosticCodeRunes)
	overCode := strings.Repeat("C", MaxDiagnosticCodeRunes+10)

	list := parseDiagnosticList("file:///q.sql", []json.RawMessage{
		rawDiagJSON(t, 0, 0, 1, exactCode, exactCode, exactMsg),
		rawDiagJSON(t, 1, 0, 2, overCode, overCode, overMsg),
	})

	if len(list.Diagnostics) != 2 {
		t.Fatalf("len = %d, want 2", len(list.Diagnostics))
	}

	d0, d1 := list.Diagnostics[0], list.Diagnostics[1]
	if d0.Message != exactMsg || d0.Code != exactCode {
		t.Fatalf("control at bound was truncated: msgRunes=%d code=%q", utf8.RuneCountInString(d0.Message), d0.Code)
	}

	if got := utf8.RuneCountInString(d1.Message); got != MaxDiagnosticMessageRunes || !strings.HasSuffix(d1.Message, "…") {
		t.Fatalf("over-bound message runes=%d (want %d), suffix ellipsis=%v", got, MaxDiagnosticMessageRunes, strings.HasSuffix(d1.Message, "…"))
	}

	if got := utf8.RuneCountInString(d1.Code); got != MaxDiagnosticCodeRunes || !strings.HasSuffix(d1.Code, "…") {
		t.Fatalf("over-bound code runes=%d (want %d): %q", got, MaxDiagnosticCodeRunes, d1.Code)
	}
}
