package compose

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/fakeacp"
)

func ghostReply(text string) fakeacp.Turn {
	return fakeacp.Turn{Chunks: []string{"Sure.\n<completion>", text, "</completion>"}}
}

// first is a result's first text, "" for none.
func first(r GhostResult) string {
	if len(r.Texts) == 0 {
		return ""
	}

	return r.Texts[0]
}

// empty reports a result with no text and no problem.
func empty(r GhostResult) bool { return len(r.Texts) == 0 && r.Problem == "" && !r.Blocked }

// prompts returns the text of each session/prompt the fake received,
// with its session ID.
func prompts(t *testing.T, record string) (texts, sessions []string) {
	t.Helper()

	for _, raw := range params(t, record, "session/prompt") {
		var p struct {
			SessionID string `json:"sessionId"`
			Prompt    []struct {
				Text string `json:"text"`
			} `json:"prompt"`
		}
		if err := json.Unmarshal([]byte(raw), &p); err != nil || len(p.Prompt) == 0 {
			t.Fatalf("prompt %s: %v", raw, err)
		}

		texts, sessions = append(texts, p.Prompt[0].Text), append(sessions, p.SessionID)
	}

	return texts, sessions
}

func skipKiroLayout(t *testing.T) {
	t.Helper()

	if runtime.GOOS == "darwin" {
		t.Skip("Prepare's Kiro layout is checked on Linux")
	}
}

// TestGhostKiroRequest checks what Kiro receives: its own agent with the
// shared guide and no tools, a session apart from Compose's with no MCP
// server, and the query, tables and temp tables inline. A multi-line
// answer comes back whole.
func TestGhostKiroRequest(t *testing.T) {
	skipKiroLayout(t)

	svc, record := fakeService(t, "kiro", fakeacp.Script{ModelStyle: "kiro", Turns: []fakeacp.Turn{
		ghostReply("o.customer_id,\n       o.net_amt\n  FROM `proj.shop.orders` AS o"),
	}}, "fast-1")
	g := NewGhost(svc)

	r := GhostRequest{
		Before: "SELECT o.order_id, ", After: "\n",
		Tables: "-- read: proj.shop.orders\n--   customer_id STRING\n", Temps: "CREATE TEMP TABLE stage AS SELECT 1 AS x;\n",
	}

	got := g.Complete(t.Context(), r, true)
	if first(got) != "o.customer_id,\n       o.net_amt\n  FROM `proj.shop.orders` AS o" || got.Problem != "" {
		t.Fatalf("got %+v", got)
	}

	news := params(t, record, "session/new")
	if len(news) != 1 || !strings.Contains(news[0], `"modeId":"bqui-complete"`) || !strings.Contains(news[0], `"mcpServers":[]`) {
		t.Fatalf("session/new: %v", news)
	}

	texts, _ := prompts(t, record)
	if len(texts) != 1 || texts[0] != BuildGhost(r) {
		t.Fatalf("prompt:\n%v", texts)
	}

	for _, want := range []string{"<tables>\n-- read: proj.shop.orders", "<temp_tables>\nCREATE TEMP TABLE stage", "<query>\nSELECT o.order_id, ⟦CURSOR⟧\n\n</query>"} {
		if !strings.Contains(texts[0], want) {
			t.Errorf("prompt lacks %q:\n%s", want, texts[0])
		}
	}

	agent, err := os.ReadFile(filepath.Join(svc.dir, "kiro-ws", ".kiro", "agents", kiroCompleteAgent+".md"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(agent), "\ntools: []\n") || !strings.HasSuffix(string(agent), CompleteBrief("")) {
		t.Errorf("agent file:\n%s", agent)
	}

	if first(g.Complete(t.Context(), r, false)) != first(got) {
		t.Error("the same request missed the cache")
	}

	if texts, _ = prompts(t, record); len(texts) != 1 {
		t.Errorf("a cached answer sent %d prompts", len(texts))
	}
}

// TestGhostOtherAgentBrief checks an agent bqui cannot isolate: the
// completion brief goes before the first prompt of each session only.
func TestGhostOtherAgentBrief(t *testing.T) {
	svc, record := fakeService(t, "fake", fakeacp.Script{Turns: []fakeacp.Turn{ghostReply("1")}}, "")
	g := NewGhost(svc)

	for i := range 2 {
		g.Complete(t.Context(), GhostRequest{Before: "SELECT " + strconv.Itoa(i)}, true)
	}

	texts, _ := prompts(t, record)
	if len(texts) != 2 || !strings.HasPrefix(texts[0], CompleteBrief("")) || strings.Contains(texts[1], "# GoogleSQL practice") {
		t.Fatalf("prompts: %q", texts)
	}
}

// TestGhostEmptyReplies: an empty tag and an empty turn are nothing to
// suggest; a reply without the tag says so, with no pause after it.
func TestGhostEmptyReplies(t *testing.T) {
	svc, _ := fakeService(t, "fake", fakeacp.Script{Turns: []fakeacp.Turn{
		ghostReply(""), {StopReason: "end_turn"}, {Chunks: []string{"no tag here"}}, ghostReply("x"),
	}}, "")
	g := NewGhost(svc)

	for i := range 2 {
		if got := g.Complete(t.Context(), GhostRequest{Before: strconv.Itoa(i)}, false); !empty(got) {
			t.Errorf("reply %d: %+v", i, got)
		}
	}

	if got := g.Complete(t.Context(), GhostRequest{Before: "2"}, false); len(got.Texts) != 0 || got.Problem != errGhostNoTag.Error() || got.Blocked {
		t.Errorf("reply without a tag: %+v", got)
	}

	if got := g.Complete(t.Context(), GhostRequest{Before: "3"}, false); first(got) != "x" {
		t.Errorf("the next automatic request was paused: %+v", got)
	}
}

// TestGhostCancel: a keystroke cancels the request in flight through
// session/cancel, and the next request gets its answer on the same
// session.
func TestGhostCancel(t *testing.T) {
	svc, record := fakeService(t, "fake", fakeacp.Script{Turns: []fakeacp.Turn{{Hang: true}, ghostReply("x")}}, "")
	g := NewGhost(svc)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan GhostResult)

	go func() { done <- g.Complete(ctx, GhostRequest{Before: "slow"}, false) }()

	if !waitUntil(5*time.Second, func() bool { return recorded(record, "session/prompt") }) {
		t.Fatal("the first request never reached the agent")
	}

	start := time.Now()

	cancel()

	if got := <-done; !empty(got) || time.Since(start) > time.Second {
		t.Fatalf("cancelled request: %+v after %s", got, time.Since(start))
	}

	if got := g.Complete(t.Context(), GhostRequest{Before: "fast"}, false); first(got) != "x" {
		t.Fatalf("after cancel: %+v", got)
	}

	if n := len(params(t, record, "session/cancel")); n != 1 {
		t.Errorf("%d session/cancel", n)
	}

	if _, sessions := prompts(t, record); sessions[0] != sessions[1] {
		t.Error("the cancel replaced the session")
	}
}

// recorded reports whether the fake has received method yet.
func recorded(record, method string) bool {
	b, err := os.ReadFile(record)

	return err == nil && strings.Contains(string(b), `"method":"`+method+`"`)
}

func waitUntil(d time.Duration, ok func() bool) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return true
		}
	}

	return ok()
}

// TestGhostSessionRotation crosses both session bounds: GhostSessionTurns
// requests share one session (the control) and the next goes to a fresh
// one; large requests move on before GhostSessionBytes.
func TestGhostSessionRotation(t *testing.T) {
	svc, record := fakeService(t, "fake", fakeacp.Script{Turns: []fakeacp.Turn{ghostReply("x")}}, "")
	g := NewGhost(svc)

	for i := range GhostSessionTurns + 1 {
		g.Complete(t.Context(), GhostRequest{Before: "SELECT " + strconv.Itoa(i)}, true)
	}

	_, sessions := prompts(t, record)
	if len(sessions) != GhostSessionTurns+1 || sessions[GhostSessionTurns-1] != sessions[0] || sessions[GhostSessionTurns] == sessions[0] {
		t.Fatalf("sessions by request: %v", sessions)
	}

	big := strings.Repeat("SELECT 1 AS x\n", GhostBeforeBytes/14)

	for i := range 12 {
		g.Complete(t.Context(), GhostRequest{Before: big + strconv.Itoa(i)}, true)
	}

	texts, sessions := prompts(t, record)
	perSession, turns := map[string]int{}, map[string]int{}

	for i, id := range sessions[GhostSessionTurns+1:] {
		perSession[id] += len(texts[GhostSessionTurns+1+i]) + len("<completion>x</completion>")
		turns[id]++
	}

	for id, n := range perSession {
		if n > GhostSessionBytes || turns[id] < 2 {
			t.Errorf("session %s held %d bytes in %d turns", id, n, turns[id])
		}
	}

	if len(perSession) < 2 {
		t.Errorf("12 large requests used %d sessions", len(perSession))
	}
}

// TestGhostCrash: a CLI that dies in a turn fails that request and
// pauses automatic requests; an explicit one restarts the CLI.
func TestGhostCrash(t *testing.T) {
	svc, record := fakeService(t, "fake", fakeacp.Script{Turns: []fakeacp.Turn{ghostReply("a"), {Exit: 3}}}, "")
	g := NewGhost(svc)

	if got := g.Complete(t.Context(), GhostRequest{Before: "1"}, false); first(got) != "a" {
		t.Fatalf("first: %+v", got)
	}

	if got := g.Complete(t.Context(), GhostRequest{Before: "2"}, false); got.Problem == "" || got.Blocked {
		t.Fatalf("crash: %+v", got)
	}

	if got := g.Complete(t.Context(), GhostRequest{Before: "3"}, false); !empty(got) {
		t.Fatalf("during the pause: %+v", got)
	}

	if got := g.Complete(t.Context(), GhostRequest{Before: "4"}, true); first(got) != "a" {
		t.Fatalf("explicit after the crash: %+v", got)
	}

	if n := len(params(t, record, "initialize")); n != 2 {
		t.Errorf("%d starts", n)
	}
}

// TestGhostAuth: a logged-out agent blocks ghost text without starting
// it again, until Compose is retried.
func TestGhostAuth(t *testing.T) {
	skipKiroLayout(t)

	svc, record := fakeService(t, "kiro", fakeacp.Script{AuthRequired: true}, "")
	g := NewGhost(svc)

	for range 2 {
		got := g.Complete(t.Context(), GhostRequest{Before: "x"}, true)
		if !got.Blocked || got.Problem != "Kiro isn't logged in" {
			t.Fatalf("got %+v", got)
		}
	}

	if n := len(params(t, record, "initialize")); n != 1 {
		t.Fatalf("%d starts while blocked", n)
	}

	svc.Reset()

	if got := g.Complete(t.Context(), GhostRequest{Before: "x"}, true); !got.Blocked {
		t.Fatalf("after Retry: %+v", got)
	}

	if n := len(params(t, record, "initialize")); n != 2 {
		t.Fatalf("Retry did not try again: %d starts", n)
	}
}

func TestGhostOff(t *testing.T) {
	svc := NewService(ServiceOptions{Dir: t.TempDir()})
	set := DefaultSettings()
	set.Agent = AgentOff
	svc.Configure(set, "")

	if got := NewGhost(svc).Complete(t.Context(), GhostRequest{}, true); !got.Blocked || got.Problem != "The Compose agent is off" {
		t.Fatalf("got %+v", got)
	}
}

// TestGhostReplyBound: a reply just under MaxGhostReplyBytes shows; one
// over it is cancelled and shows nothing.
func TestGhostReplyBound(t *testing.T) {
	under := strings.Repeat("x", MaxGhostReplyBytes-len("<completion></completion>"))
	svc, record := fakeService(t, "fake", fakeacp.Script{Turns: []fakeacp.Turn{
		{Chunks: []string{"<completion>", under, "</completion>"}},
		{Chunks: []string{"<completion>", under + strings.Repeat("x", 14), "tail", "</completion>"}, ChunkDelayMS: 50},
	}}, "")
	g := NewGhost(svc)

	if got := g.Complete(t.Context(), GhostRequest{Before: "1"}, false); first(got) != under {
		t.Fatalf("under the bound: %d bytes, %q", len(first(got)), got.Problem)
	}

	if got := g.Complete(t.Context(), GhostRequest{Before: "2"}, false); first(got) != "" || got.Problem != errGhostTooLong.Error() {
		t.Fatalf("over the bound: %d bytes, %q", len(first(got)), got.Problem)
	}

	if !waitUntil(2*time.Second, func() bool { return recorded(record, "session/cancel") }) {
		t.Error("no session/cancel")
	}
}

// TestGhostTimeout: the turn's own limit ends a slow reply; a reply that
// arrives under it shows.
func TestGhostTimeout(t *testing.T) {
	old := ghostTurnTimeout
	ghostTurnTimeout = 400 * time.Millisecond

	t.Cleanup(func() { ghostTurnTimeout = old })

	svc, _ := fakeService(t, "fake", fakeacp.Script{Turns: []fakeacp.Turn{
		{DelayMS: 100, Chunks: []string{"<completion>a</completion>"}},
		{Hang: true},
	}}, "")
	g := NewGhost(svc)

	if got := g.Complete(t.Context(), GhostRequest{Before: "1"}, false); first(got) != "a" {
		t.Fatalf("under the limit: %+v", got)
	}

	start := time.Now()
	if got := g.Complete(t.Context(), GhostRequest{Before: "2"}, false); got.Problem == "" || time.Since(start) > 2*time.Second {
		t.Fatalf("over the limit: %+v after %s", got, time.Since(start))
	}
}

// TestGhostCache: GhostCacheEntries answers are kept; one more evicts the
// oldest.
func TestGhostCache(t *testing.T) {
	svc, record := fakeService(t, "fake", fakeacp.Script{Turns: []fakeacp.Turn{ghostReply("x")}}, "")
	g := NewGhost(svc)
	ask := func(i int) { g.Complete(t.Context(), GhostRequest{Before: strconv.Itoa(i)}, true) }

	for i := range GhostCacheEntries {
		ask(i)
	}

	ask(0)

	if n := len(params(t, record, "session/prompt")); n != GhostCacheEntries {
		t.Fatalf("at the bound: %d prompts", n)
	}

	ask(GhostCacheEntries)
	ask(0)

	if n := len(params(t, record, "session/prompt")); n != GhostCacheEntries+2 {
		t.Fatalf("after eviction: %d prompts", n)
	}
}

// TestGhostIdle: an idle session closes after keep_warm, so it never
// keeps the CLI running past it.
func TestGhostIdle(t *testing.T) {
	svc, record := fakeService(t, "fake", fakeacp.Script{SessionCaps: []string{"delete"}, Turns: []fakeacp.Turn{ghostReply("x")}}, "")
	set := svc.Settings()
	set.KeepWarm = 300 * time.Millisecond
	svc.Configure(set, "")

	g := NewGhost(svc)
	g.Complete(t.Context(), GhostRequest{Before: "1"}, true)

	if n := len(params(t, record, "session/delete")); n != 0 {
		t.Fatalf("closed at once: %d", n)
	}

	if !waitUntil(3*time.Second, func() bool { return recorded(record, "session/delete") }) {
		t.Fatal("the idle session stayed open")
	}
}

func TestBuildGhostBounds(t *testing.T) {
	line := strings.Repeat("y", 99) + "\n"
	huge := strings.Repeat(line, 4*GhostBeforeBytes/len(line))

	p := BuildGhost(GhostRequest{Before: huge + "SELECT ", After: "FROM t\n" + huge, Tables: huge, Temps: huge})
	if len(p) > MaxGhostPromptBytes {
		t.Fatalf("prompt of %d bytes, over %d", len(p), MaxGhostPromptBytes)
	}

	if !strings.Contains(p, "\n"+line[:len(line)-1]+"\nSELECT ⟦CURSOR⟧FROM t\n") {
		t.Error("the cut does not keep whole lines next to the cursor")
	}

	// Parts just under their bounds go whole.
	r := GhostRequest{
		Before: strings.Repeat("b", GhostBeforeBytes), After: strings.Repeat("a", GhostAfterBytes),
		Tables: strings.Repeat(line, GhostTablesBytes/len(line)), Temps: strings.Repeat(line, GhostTempsBytes/len(line)),
	}

	p = BuildGhost(r)
	for _, part := range []string{r.Before + markCursor + r.After, strings.TrimSpace(r.Tables), strings.TrimSpace(r.Temps)} {
		if !strings.Contains(p, part) {
			t.Fatalf("a part under its bound was cut (%d bytes)", len(part))
		}
	}

	if len(p) > MaxGhostPromptBytes {
		t.Fatalf("prompt of %d bytes, over %d", len(p), MaxGhostPromptBytes)
	}

	// One more byte cuts each, at a character boundary.
	cut := BuildGhost(GhostRequest{Before: "é" + r.Before, After: r.After + "é"})
	if !strings.Contains(cut, "<query>\n"+r.Before+markCursor+r.After+"\n</query>") {
		t.Error("one more character was not cut")
	}
}

// TestGhostAlternatives: a request for alternatives says how many in its
// prompt and gets the different texts back, best first, within the bound;
// one without asks for none.
func TestGhostAlternatives(t *testing.T) {
	svc, record := fakeService(t, "fake", fakeacp.Script{Turns: []fakeacp.Turn{
		{Chunks: []string{
			"<completion>a</completion>\n<completion>b</completion><completion>a</completion>",
			"<completion>c</completion><completion>d</completion><completion>e</completion>",
		}},
		{Chunks: []string{"<completion>a</completion><completion>b</completion>"}},
	}}, "")
	g := NewGhost(svc)

	if got := g.Complete(t.Context(), GhostRequest{Before: "SELECT ", Alternatives: GhostAlternatives}, true); strings.Join(got.Texts, "|") != "a|b|c|d" {
		t.Fatalf("alternatives: %+v", got)
	}

	if got := g.Complete(t.Context(), GhostRequest{Before: "SELECT 1"}, false); strings.Join(got.Texts, "|") != "a" {
		t.Fatalf("one: %+v", got)
	}

	texts, _ := prompts(t, record)
	if len(texts) != 2 || !strings.HasSuffix(texts[0], "</query>\n\n<alternatives>4</alternatives>\n") || strings.Contains(texts[1], "<alternatives>") {
		t.Fatalf("prompts: %q", texts)
	}

	if !strings.Contains(BuildGhost(GhostRequest{Alternatives: 99}), "<alternatives>4</alternatives>") {
		t.Error("alternatives over the bound were not cut")
	}
}

func TestParseGhost(t *testing.T) {
	for _, c := range []struct{ reply, before, after, want string }{
		{"<completion>a, b</completion>", "SELECT ", "", "a, b"},
		{"text first <completion>\n  JOIN u\n</completion> and after", "  FROM t", "\n", "\n  JOIN u"},
		{"<completion>\nHAVING x\n</completion>", "GROUP BY a\n", "ORDER BY 1", "HAVING x\n"},
		{"<completion>```sql\nEND\n```</completion>", "CASE WHEN a THEN 1 ", "", "END"},
		{"<completion>a⟦CURSOR⟧b</completion>", "", "", "ab"},
		{"<completion> \n </completion>", "", "", ""},
		{"<completion>unterminated", "", "", ""},
		{"no tag", "", "", ""},
	} {
		if got := strings.Join(ParseGhost(c.reply, c.before, c.after, 1), "|"); got != c.want {
			t.Errorf("ParseGhost(%q, %q, %q) = %q, want %q", c.reply, c.before, c.after, got, c.want)
		}
	}
}

func TestGhostTemps(t *testing.T) {
	stmt := func(line int, text string) lsp.StatementInfo {
		return lsp.StatementInfo{Text: text, Range: lsp.Range{
			Start: lsp.Position{Line: line}, End: lsp.Position{Line: line + strings.Count(text, "\n"), Character: 80},
		}}
	}
	stmts := []lsp.StatementInfo{
		stmt(0, "CREATE TEMP TABLE stage AS SELECT 1 AS a;"),
		stmt(1, "CREATE TEMP TABLE other AS SELECT 2 AS b;"),
		stmt(2, "CREATE TEMP TABLE stage AS SELECT 3 AS c"),
		stmt(3, "SELECT 4;"),
		stmt(4, "SELECT c FROM stage JOIN later USING (c)"),
		stmt(5, "CREATE TEMP TABLE later AS SELECT 5 AS c;"),
	}
	creates := []TempCreate{{"stage", []int{0, 2}}, {"other", []int{1}}, {"later", []int{5}}, {"Stage", []int{3}}}
	at := lsp.Position{Line: 4, Character: 10}

	if got := GhostTemps(stmts, creates, at, "SELECT c"); got != "CREATE TEMP TABLE stage AS SELECT 3 AS c;\n" {
		t.Errorf("window from line 4: %q", got)
	}

	// The statement shows in the window: nothing to repeat.
	if got := GhostTemps(stmts, creates, at, "x\nx\nSELECT 4;\nSELECT c"); got != "" {
		t.Errorf("window from line 1: %q", got)
	}

	if got := GhostTemps(nil, creates, at, ""); got != "" {
		t.Errorf("no statements: %q", got)
	}

	// Nearest first within the bound, printed in script order.
	big := strings.Repeat("x", GhostTempsBytes/2)
	stmts = []lsp.StatementInfo{
		stmt(0, "CREATE TEMP TABLE a AS SELECT '"+big+"' AS v;"),
		stmt(1, "CREATE TEMP TABLE b AS SELECT 1 AS v;"),
		stmt(2, "CREATE TEMP TABLE c AS SELECT '"+big+"' AS v;"),
		stmt(3, "SELECT v FROM a, b, c"),
	}

	got := GhostTemps(stmts, []TempCreate{{"a", []int{0}}, {"b", []int{1}}, {"c", []int{2}}}, lsp.Position{Line: 3}, "")
	if !strings.HasPrefix(got, "CREATE TEMP TABLE b") || !strings.Contains(got, "TABLE c") || strings.Contains(got, "TABLE a ") || len(got) > GhostTempsBytes {
		t.Errorf("over the bound: %d bytes, %.60q", len(got), got)
	}
}

// sessionOf is the sessionId in a recorded request's params.
func sessionOf(t *testing.T, raw string) string {
	t.Helper()

	var p struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}

	return p.SessionID
}

// TestGhostLowEffortCodex opens a Compose box at deep-1 high, then asks
// for ghost text, against a fake agent that lists its levels as
// codex-acp does: the ghost session selects deep-1 at low, the box keeps
// high for its next request, the next box opens at high again, and the
// settings and the status bar never see low.
func TestGhostLowEffortCodex(t *testing.T) {
	svc, record := fakeService(t, "codex", fakeacp.Script{ModelStyle: "codex", Turns: []fakeacp.Turn{
		ghostReply("1"),
		{Chunks: []string{"<answer>It groups by user.</answer>"}},
	}}, "deep-1")

	set := svc.Settings()
	a := set.Agents["codex"]
	a.Effort = "high"
	set.Agents["codex"] = a
	svc.Configure(set, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	if box.ModelID() != "deep-1[high]" {
		t.Fatalf("box model %q", box.ModelID())
	}

	title, _ := titleItems(svc.StatusMenu())

	if got := NewGhost(svc).Complete(t.Context(), GhostRequest{Before: "SELECT "}, true); first(got) != "1" {
		t.Fatalf("ghost %+v", got)
	}

	if _, err = box.Send(t.Context(), stmtRequest(t), nil); err != nil {
		t.Fatal(err)
	}

	next, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()

	_, sessions := prompts(t, record)
	if len(sessions) != 2 || sessions[0] == sessions[1] || sessions[1] != "fake-session-1" {
		t.Fatalf("prompt sessions %q", sessions)
	}

	want := []string{"fake-session-1 deep-1[high]", sessions[0] + " deep-1[low]", "fake-session-3 deep-1[high]"}

	var got []string

	for _, raw := range params(t, record, "session/set_model") {
		var p struct {
			ModelID string `json:"modelId"`
		}
		_ = json.Unmarshal([]byte(raw), &p)
		got = append(got, sessionOf(t, raw)+" "+p.ModelID)
	}

	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("set_model %q, want %q", got, want)
	}

	if box.ModelID() != "deep-1[high]" || next.ModelID() != "deep-1[high]" {
		t.Errorf("box models %q, %q", box.ModelID(), next.ModelID())
	}

	if after := svc.Settings().Agents["codex"]; after.Model != "deep-1" || after.Effort != "high" {
		t.Errorf("settings %+v", after)
	}

	if after, _ := titleItems(svc.StatusMenu()); after != title || !strings.HasSuffix(after, "Deep 1 (high)") {
		t.Errorf("status %q, before the ghost request %q", after, title)
	}
}

// TestGhostLowEffortKiro is TestGhostLowEffortCodex for a model that
// takes its level through Kiro's effort option: the ghost session sets
// low, and nothing touches the box's session.
func TestGhostLowEffortKiro(t *testing.T) {
	skipKiroLayout(t)

	svc, record := fakeService(t, "kiro", fakeacp.Script{ModelStyle: "kiro38", SessionCaps: []string{"delete"}, Turns: []fakeacp.Turn{
		ghostReply("1"),
	}}, "think-1")

	set := svc.Settings()
	a := set.Agents["kiro"]
	a.Effort = "high"
	set.Agents["kiro"] = a
	svc.Configure(set, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	if got := NewGhost(svc).Complete(t.Context(), GhostRequest{Before: "SELECT "}, true); first(got) != "1" {
		t.Fatalf("ghost %+v", got)
	}

	var efforts []string

	for _, raw := range params(t, record, "session/set_config_option") {
		if strings.Contains(raw, `"configId":"effortLevel"`) {
			var p struct {
				Value string `json:"value"`
			}
			_ = json.Unmarshal([]byte(raw), &p)
			efforts = append(efforts, sessionOf(t, raw)+" "+p.Value)
		}
	}

	if got := strings.Join(efforts, "|"); got != "fake-session-1 high|fake-session-2 low" {
		t.Errorf("effortLevel %q", got)
	}

	if box.Effort() != "high" || svc.Settings().Agents["kiro"].Effort != "high" {
		t.Errorf("box effort %q, settings %+v", box.Effort(), svc.Settings().Agents["kiro"])
	}
}
