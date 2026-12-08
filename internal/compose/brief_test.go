package compose

import (
	"strings"
	"testing"
)

func TestBriefBound(t *testing.T) {
	if len(brief) > MaxBriefBytes {
		t.Errorf("brief is %d bytes, over %d (4,000 tokens)", len(brief), MaxBriefBytes)
	}

	withTools := BriefWithTools("", true)
	if len(withTools) > MaxBriefBytes {
		t.Errorf("brief with tools is %d bytes, over %d (4,000 tokens)", len(withTools), MaxBriefBytes)
	}

	if !strings.Contains(withTools, "describe_table") || !strings.Contains(withTools, "search_tables") {
		t.Error("BriefWithTools(true) does not mention describe_table and search_tables")
	}

	if strings.Contains(withTools, "You have no tools") {
		t.Error("BriefWithTools(true) still says You have no tools")
	}

	t.Logf("brief: %d bytes (with tools: %d bytes), about %d tokens at 4 bytes per token", len(brief), len(withTools), len(withTools)/4)
}

// The brief names every tag the parser knows and every marker the prompt
// uses, so the two cannot drift apart.
func TestBriefMatchesContract(t *testing.T) {
	for s := ScopeInsert; s <= ScopeQuestions; s++ {
		if !strings.Contains(brief, "`<"+s.Tag()+">`") {
			t.Errorf("brief does not describe <%s>", s.Tag())
		}
	}

	for _, m := range []string{markStmt, markStmtEnd, markSel, markSelEnd, markCursor, "<summary>", "<tables>", "<query>", "<instruction>"} {
		if !strings.Contains(brief, m) {
			t.Errorf("brief does not mention %s", m)
		}
	}

	// The examples in the brief parse as replies.
	for _, ex := range []string{"<insert_at_cursor>\nHAVING COUNT(*) > 10\n</insert_at_cursor>", "<answer>The number"} {
		if !strings.Contains(brief, ex) {
			t.Errorf("example %q missing", ex)
		}
	}
}

func TestBriefRules(t *testing.T) {
	if Brief("  \n") != brief {
		t.Error("blank rules changed the brief")
	}

	got := Brief("Always alias tables with two letters.\n")
	if !strings.HasPrefix(got, brief) || !strings.HasSuffix(got, "Always alias tables with two letters.\n") {
		t.Errorf("rules not appended:\n%s", got[len(brief):])
	}
}
