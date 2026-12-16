package compose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/formatter"
	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/fakeacp"
)

type fakeHost struct {
	msgs chan Message
	win  chan Message // Compose window messages

	mu         sync.Mutex
	statements []lsp.StatementInfo
	stmtCalls  int
	tables     *lsp.DocumentTablesResult
	refs       []string   // the last call's extra refs
	calls      [][]string // every call's extra refs
	chosen     []string   // ModelChosen calls, as "agent/model" or "agent/model@effort"
	docTables  func(uri string, refs []string) (lsp.DocumentTablesResult, error)
	searchHits []TableSearchHit
	searchGot  []string
	dryEnabled bool
	dryOK      map[string]bool
	dryRunFn   func(ctx context.Context, uri, sql string) (string, error)
	dryCalls   []string
}

func (h *fakeHost) ModelChosen(agent string, p Pick) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s := agent + "/" + p.Model
	if p.Effort != "" {
		s += "@" + p.Effort
	}

	h.chosen = append(h.chosen, s)
}

func newHost() *fakeHost {
	return &fakeHost{msgs: make(chan Message, 256), win: make(chan Message, 256)}
}

func (h *fakeHost) Send(m Message) { h.msgs <- m }

func (h *fakeHost) Window(m Message) { h.win <- m }

func (h *fakeHost) Statements(context.Context, string) ([]lsp.StatementInfo, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.stmtCalls++

	return h.statements, nil
}

func (h *fakeHost) DocumentTables(_ context.Context, uri string, refs []string) (lsp.DocumentTablesResult, error) {
	h.mu.Lock()
	h.refs = refs
	h.calls = append(h.calls, refs)
	fn := h.docTables
	tables := h.tables
	h.mu.Unlock()

	if fn != nil {
		return fn(uri, refs)
	}

	if tables == nil {
		return lsp.DocumentTablesResult{}, errors.New("method not found")
	}

	return *tables, nil
}

func (h *fakeHost) PrintOptions(string) *formatter.PrintOptions { return nil }

func (h *fakeHost) SearchTables(_ context.Context, words string) []TableSearchHit {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.searchGot = append(h.searchGot, words)

	return slices.Clone(h.searchHits)
}

func (h *fakeHost) DryRunEnabled(string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.dryEnabled
}

func (h *fakeHost) HasDryRunOK(_, sql string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.dryOK[strings.TrimSpace(sql)]
}

func (h *fakeHost) DryRun(ctx context.Context, uri, sql string) (string, error) {
	h.mu.Lock()
	h.dryCalls = append(h.dryCalls, sql)
	fn := h.dryRunFn
	h.mu.Unlock()

	if fn != nil {
		return fn(ctx, uri, sql)
	}

	return "", nil
}

// next waits for the next message of op (and phase, when given),
// failing on any stopped state that was not asked for.
func (h *fakeHost) next(t *testing.T, op, phase string) Message {
	t.Helper()

	timeout := time.After(10 * time.Second)

	for {
		select {
		case m := <-h.msgs:
			if m.Op == op && (phase == "" || m.Phase == phase) {
				return m
			}

			if m.Phase == "stopped" && phase != "stopped" {
				t.Fatalf("unexpected stop: %+v", m.Error)
			}
		case <-timeout:
			t.Fatalf("no %s/%s message", op, phase)
		}
	}
}

// quiet checks that no message arrives for a while.
func (h *fakeHost) quiet(t *testing.T, d time.Duration) {
	t.Helper()

	select {
	case m := <-h.msgs:
		t.Errorf("unexpected message %+v", m)
	case <-time.After(d):
	}
}

func handle(c *Controller, v map[string]any) {
	b, _ := json.Marshal(v)
	c.Handle(b)
}

// stmts gives the host bqpls statements for doc: each "SELECT …" up to
// its semicolon, on one line each.
func stmts(doc string) []lsp.StatementInfo {
	var out []lsp.StatementInfo

	for i, line := range strings.Split(doc, "\n") {
		if text := strings.TrimSuffix(line, ";"); strings.HasPrefix(text, "SELECT") {
			out = append(out, lsp.StatementInfo{Text: text, Range: lsp.Range{
				Start: lsp.Position{Line: i}, End: lsp.Position{Line: i, Character: len(text)},
			}})
		}
	}

	return out
}

func newController(t *testing.T, s fakeacp.Script) (*Controller, *fakeHost, string) {
	t.Helper()

	svc, record := fakeService(t, "local", s, "")
	h := newHost()
	c := NewController(svc, h, slog.New(slog.DiscardHandler))
	t.Cleanup(c.Close)

	return c, h, record
}

const ctlDoc = "SELECT 1;\nSELECT a FROM t;\n"

// TestControllerTablesUnparsed covers a target statement that does not
// parse. bqpls lists its tables anyway (since bqlang v1.13.0, as the
// fake does here), so compose names no extra refs from the query text:
// opening the box still asks for the document's tables, which makes
// bqpls fetch the uncached ones, and the block shows the statement's
// table as read with its columns.
func TestControllerTablesUnparsed(t *testing.T) {
	c, h, record := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{{Chunks: []string{
		"<insert_at_cursor> THEN 1 ELSE 0 END AS shipped_ind</insert_at_cursor>",
	}}}})

	doc := "SELECT 1 FROM `p.d.other`;\nSELECT CASE WHEN status = 'x'\n  FROM `p.d.orders`;\n"
	h.statements = []lsp.StatementInfo{
		{Text: "SELECT 1 FROM `p.d.other`", Range: lsp.Range{End: lsp.Position{Character: 25}}},
		{Text: "SELECT CASE WHEN status = 'x'\n  FROM `p.d.orders`", Range: lsp.Range{
			Start: lsp.Position{Line: 1}, End: lsp.Position{Line: 2, Character: 19},
		}},
	}
	h.tables = &lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{
		{Ref: "p.d.other", Role: "read", Statement: 0},
		{Ref: "p.d.orders", Role: "read", Statement: 1, Meta: &lsp.TableMetaInfo{
			Type: "TABLE", Columns: []lsp.TableColumnInfo{{Name: "status", Type: "STRING"}},
		}},
	}}
	cursor := strings.Index(doc, "'x'") + 3

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql", "uri": "file:///q.sql", "text": doc, "cursor": cursor})
	h.next(t, "state", "ready")

	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		calls := slices.Clone(h.calls)
		h.mu.Unlock()

		if len(calls) == 1 {
			if len(calls[0]) != 0 {
				t.Errorf("prefetch refs %q, want none (bqpls lists the document's tables)", calls[0])
			}

			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("no prefetch: %q", calls)
		}

		time.Sleep(10 * time.Millisecond)
	}

	handle(c, map[string]any{"op": "send", "id": 1, "text": doc, "cursor": cursor, "instruction": "complete the case"})
	h.next(t, "needText", "")
	handle(c, map[string]any{"op": "merge", "id": 1, "text": doc})
	h.next(t, "review", "review")

	if len(h.refs) != 0 {
		t.Errorf("send refs %q, want none (the instruction names no table)", h.refs)
	}

	prompt := params(t, record, "session/prompt")
	if len(prompt) != 1 || !strings.Contains(prompt[0], `-- read: p.d.orders  TABLE\nstatus STRING`) ||
		strings.Contains(prompt[0], "-- named: p.d.") {
		t.Errorf("prompt %s", prompt)
	}
}

// waitCalls waits until the host has seen n documentTables calls and
// returns them.
func waitCalls(t *testing.T, h *fakeHost, n int) [][]string {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for {
		h.mu.Lock()
		calls := slices.Clone(h.calls)
		h.mu.Unlock()

		if len(calls) >= n {
			return calls
		}

		if time.Now().After(deadline) {
			t.Fatalf("%d documentTables calls, want %d: %q", len(calls), n, calls)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// TestControllerPickedTables covers Compose in New Query… from a table's
// menu: an empty query still prefetches the picked table, a table picked
// while the box is open is prefetched too, and the request lists the
// picked tables first, marked as picked, even one the query also reads.
func TestControllerPickedTables(t *testing.T) {
	c, h, record := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{{Chunks: []string{
		"<replace_document>SELECT order_id FROM `p.sales.orders`;</replace_document>",
	}}}})

	orders := &lsp.TableMetaInfo{Type: "TABLE", Columns: []lsp.TableColumnInfo{{Name: "order_id", Type: "INT64"}}}
	h.tables = &lsp.DocumentTablesResult{Extra: []lsp.ExtraTableEntry{
		{Ref: "p.sales.orders", Meta: orders},
		{Ref: "p.sales.stores"},
	}}

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql", "uri": "file:///q.sql", "tables": []string{"`p.sales.orders`"}})
	h.next(t, "state", "ready")

	if calls := waitCalls(t, h, 1); !slices.Equal(calls[0], []string{"p.sales.orders"}) {
		t.Errorf("prefetch refs %q", calls[0])
	}

	handle(c, map[string]any{"op": "tables", "id": 1, "uri": "file:///q.sql", "tables": []string{"p.sales.orders", "p.sales.stores"}})

	if calls := waitCalls(t, h, 2); !slices.Equal(calls[1], []string{"p.sales.orders", "p.sales.stores"}) {
		t.Errorf("second prefetch refs %q", calls[1])
	}

	handle(c, map[string]any{
		"op": "send", "id": 1, "text": "", "instruction": "list the order ids from P.SALES.ORDERS",
		"tables": []string{"p.sales.orders", "p.sales.stores"},
	})
	h.next(t, "needText", "")

	if want := []string{"p.sales.orders", "p.sales.stores"}; !slices.Equal(h.refs, want) {
		t.Errorf("send refs %q, want %q (picked first, no repeat)", h.refs, want)
	}

	prompt := params(t, record, "session/prompt")
	if len(prompt) != 1 ||
		!strings.Contains(prompt[0], `-- picked: p.sales.orders  TABLE\norder_id INT64`) ||
		!strings.Contains(prompt[0], `-- picked: p.sales.stores  (schema not loaded)`) {
		t.Errorf("prompt %s", prompt)
	}
}

// TestControllerModel switches a box's model from its picker: ready
// lists the models, a switch answers with ready on the new model and
// tells the host, and a failed switch keeps the model with a warning.
func TestControllerModel(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{})

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql", "uri": "file:///q.sql"})

	ready := h.next(t, "state", "ready")
	if ready.ModelID != "big-1" || len(ready.Models) != 3 || ready.Models[1].ID != "small-1" || len(ready.Models[2].Levels) != 2 {
		t.Errorf("ready %+v", ready)
	}

	handle(c, map[string]any{"op": "model", "id": 1, "model": "small-1"})

	if m := h.next(t, "state", "ready"); m.ModelID != "small-1" || m.Model != "Small 1" || m.Warning != "" {
		t.Errorf("after switch %+v", m)
	}

	handle(c, map[string]any{"op": "model", "id": 1, "model": "gone-9"})

	if m := h.next(t, "state", "ready"); m.ModelID != "small-1" || !strings.Contains(m.Warning, "Could not switch to gone-9") {
		t.Errorf("after a failed switch %+v", m)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if !slices.Equal(h.chosen, []string{"local/small-1"}) {
		t.Errorf("chosen %q", h.chosen)
	}
}

// TestControllerEffort switches a Kiro-style box to a model's level: the
// page sends the model with the effort, ready reports the level, and the
// host hears both.
func TestControllerEffort(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{ModelStyle: "kiro"})

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql", "uri": "file:///q.sql"})

	ready := h.next(t, "state", "ready")
	if len(ready.Models) != 3 || len(ready.Models[2].Levels) != 3 || ready.Models[2].Levels[0] != (Level{Effort: "low", ID: "think-1", Name: "Low"}) {
		t.Errorf("ready %+v", ready.Models)
	}

	handle(c, map[string]any{"op": "model", "id": 1, "model": "think-1", "effort": "high"})

	if m := h.next(t, "state", "ready"); m.ModelID != "think-1" || m.Effort != "high" || m.Model != "Think 1 (High)" || m.Warning != "" {
		t.Errorf("after switch %+v", m)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if !slices.Equal(h.chosen, []string{"local/think-1@high"}) {
		t.Errorf("chosen %q", h.chosen)
	}
}

// TestControllerNoPrefetch: without query text, or with schemas off,
// opening a box asks bqpls nothing.
func TestControllerNoPrefetch(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{})
	h.tables = &lsp.DocumentTablesResult{}

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql", "uri": "file:///q.sql"})
	h.next(t, "state", "ready")

	set := c.svc.Settings()
	set.SendSchemas = false
	c.svc.Configure(set, "")

	handle(c, map[string]any{"op": "open", "id": 2, "doc": "/r.sql", "uri": "file:///r.sql", "text": "SELECT 1 FROM a.b", "cursor": 3})
	h.next(t, "state", "ready")
	time.Sleep(100 * time.Millisecond)

	h.mu.Lock()
	defer h.mu.Unlock()

	if len(h.calls) != 0 {
		t.Errorf("prefetch calls %q", h.calls)
	}
}

func TestControllerReview(t *testing.T) {
	c, h, record := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{{Chunks: []string{
		"<summary>Added b.</summary><replace_statement>", "SELECT a, b FROM t;", "</replace_statement>",
	}}}})
	h.statements = stmts(ctlDoc)
	h.tables = &lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{{Ref: "p.d.t", Role: "read", Statement: 1}}}

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql", "uri": "file:///q.sql"})

	ready := h.next(t, "state", "ready")
	if ready.Name != "local" || ready.Model != "Big 1" || !strings.Contains(ready.Notice, "sends this query") {
		t.Errorf("ready %+v", ready)
	}

	cursor := strings.Index(ctlDoc, "a FROM") // UTF-16 offset equals bytes here
	handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "cursor": cursor, "instruction": "add b from p.d.t"})

	h.next(t, "state", "waiting")

	if !c.Busy() {
		t.Error("not busy during a request")
	}

	need := h.next(t, "needText", "")
	if need.Label != "Replacing statement" {
		t.Errorf("needText %+v", need)
	}

	// The user typed a comment line above while waiting.
	current := "-- mine\n" + ctlDoc
	handle(c, map[string]any{"op": "merge", "id": 1, "text": current, "mergeId": 42})

	rev := h.next(t, "review", "review")
	if rev.MergeID != 42 || rev.Summary != "Added b." || rev.Conflict != "" || len(rev.Changes) != 1 {
		t.Fatalf("review %+v", rev)
	}

	if got := Apply(current, rev.Changes); got != "-- mine\nSELECT 1;\nSELECT a, b\n  FROM t;\n" {
		t.Errorf("merged %q", got)
	}

	prompt := params(t, record, "session/prompt")
	if len(prompt) != 1 || !strings.Contains(prompt[0], `⟦STMT⟧SELECT ⟦CURSOR⟧a FROM t⟦/STMT⟧`) ||
		!strings.Contains(prompt[0], "-- read: p.d.t") {
		t.Errorf("prompt %s", prompt)
	}

	if h.refs == nil || h.refs[0] != "p.d.t" {
		t.Errorf("instruction refs %q", h.refs)
	}

	handle(c, map[string]any{"op": "done", "id": 1})

	if c.Busy() {
		t.Error("busy after done")
	}

	// The notice shows once per backend and launch.
	handle(c, map[string]any{"op": "open", "id": 2, "doc": "/q.sql"})

	if m := h.next(t, "state", "ready"); m.Notice != "" {
		t.Errorf("notice shown again: %q", m.Notice)
	}
}

func TestControllerAnswer(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{{Chunks: []string{"<answer>Counts rows.</answer>"}}}})

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql"})
	handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "cursor": 0, "instruction": "what is this?"})

	if m := h.next(t, "answer", ""); m.Text != "Counts rows." {
		t.Errorf("answer %+v", m)
	}

	if c.Busy() {
		t.Error("an answer keeps the box busy")
	}
}

func TestControllerStop(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{{Hang: true}}})

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql"})
	handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "instruction": "x"})
	h.next(t, "state", "waiting")

	handle(c, map[string]any{"op": "stop", "id": 1})

	if m := h.next(t, "state", "stopped"); m.Error == nil || m.Error.Text != "Stopped" {
		t.Errorf("stopped %+v", m)
	}

	// The cancelled request says nothing more.
	h.quiet(t, 300*time.Millisecond)

	if c.Busy() {
		t.Error("busy after stop")
	}
}

// A second Compose discards the first. Each box runs its own fake process
// (agents "local" and "other"): the fake numbers no sessions, so two on
// one process would share their cancel.
func TestControllerOneAtATime(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{{Hang: true}}})
	other, _ := fakeService(t, "other", fakeacp.Script{Turns: []fakeacp.Turn{{Chunks: []string{"<answer>x</answer>"}}}}, "")

	set := c.svc.Settings()
	set.Agents["other"] = other.Settings().Agents["other"]
	c.svc.Configure(set, "")

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/a.sql"})
	handle(c, map[string]any{"op": "open", "id": 2, "doc": "/b.sql", "agent": "other"})
	handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "instruction": "x"})
	h.next(t, "state", "waiting")

	handle(c, map[string]any{"op": "send", "id": 2, "text": ctlDoc, "instruction": "y"})

	if m := h.next(t, "discarded", ""); m.ID != 1 {
		t.Errorf("discarded %+v", m)
	}

	if m := h.next(t, "answer", ""); m.ID != 2 {
		t.Errorf("answer for box %d", m.ID)
	}
}

// Turning Compose off ends a running request and tells the box why.
func TestControllerDisable(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{{Hang: true}}})

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql"})
	handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "instruction": "x"})
	h.next(t, "state", "waiting")

	c.Disable("Compose is off")

	m := h.next(t, "state", "stopped")
	if m.Error == nil || m.Error.Kind != "off" || m.Error.Text != "Compose is off" || c.Busy() {
		t.Errorf("stopped %+v, busy %v", m.Error, c.Busy())
	}

	h.quiet(t, 300*time.Millisecond)
}

// A box whose CLI was not logged in retries when bqui comes back to the
// front, backing off 5 s, 10 s, …; once the login works the box is ready.
func TestControllerRetryOnReturn(t *testing.T) {
	c, h, record := newController(t, fakeacp.Script{AuthRequired: true})

	var (
		mu    sync.Mutex
		clock = time.Unix(1_000_000, 0)
	)

	c.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()

		return clock
	}
	advance := func(d time.Duration) {
		mu.Lock()
		clock = clock.Add(d)
		mu.Unlock()
	}

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql"})
	h.next(t, "state", "stopped")

	// Before the first wait: nothing.
	advance(4 * time.Second)
	c.RetryOnReturn()
	h.quiet(t, 200*time.Millisecond)

	advance(time.Second)
	c.RetryOnReturn()
	h.next(t, "state", "starting")

	if m := h.next(t, "state", "stopped"); m.Error == nil || m.Error.Kind != "auth" {
		t.Fatalf("retry: %+v", m.Error)
	}

	// The wait doubled to 10 s.
	advance(9 * time.Second)
	c.RetryOnReturn()
	h.quiet(t, 200*time.Millisecond)

	// The user logged in meanwhile.
	script := filepath.Join(filepath.Dir(record), "script.json")
	if err := os.WriteFile(script, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	advance(time.Second)
	c.RetryOnReturn()
	h.next(t, "state", "starting")
	h.next(t, "state", "ready")

	// A ready box is not retried.
	advance(time.Hour)
	c.RetryOnReturn()
	h.quiet(t, 200*time.Millisecond)

	if n := len(params(t, record, "initialize")); n != 3 {
		t.Errorf("%d starts, want 3", n)
	}
}

// Only a login or a missing CLI retries on return; a broken CLI waits
// for the Retry button.
func TestControllerRetryOnReturnSkipsBroken(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{ExitBeforeInit: 2})
	c.now = func() time.Time { return time.Unix(2_000_000, 0) }

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql"})

	if m := h.next(t, "state", "stopped"); m.Error == nil || m.Error.Kind != "broken" {
		t.Fatalf("error %+v", m.Error)
	}

	c.now = func() time.Time { return time.Unix(3_000_000, 0) }
	c.RetryOnReturn()
	h.quiet(t, 300*time.Millisecond)
}

func TestControllerAuth(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{AuthRequired: true})

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql"})

	m := h.next(t, "state", "stopped")
	if m.Error == nil || m.Error.Kind != "auth" || !strings.Contains(m.Error.Text, "isn't logged in") {
		t.Errorf("error %+v", m.Error)
	}
}

// An answer that breaks parsing gets one retry in the same session.
func TestControllerParseRetry(t *testing.T) {
	c, h, record := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{
		{Chunks: []string{"<replace_statement>SELECT a FROM t WHERE</replace_statement>"}},
		{Chunks: []string{"<replace_statement>SELECT a FROM t WHERE a > 1</replace_statement>"}},
	}})
	h.statements = stmts(ctlDoc)

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql"})
	handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "cursor": strings.Index(ctlDoc, "a FROM"), "instruction": "filter"})
	h.next(t, "needText", "")
	handle(c, map[string]any{"op": "merge", "id": 1, "text": ctlDoc})

	rev := h.next(t, "review", "")
	if rev.ParseError != "" || Apply(ctlDoc, rev.Changes) != "SELECT 1;\nSELECT a\n  FROM t\n WHERE a > 1;\n" {
		t.Errorf("review %+v", rev)
	}

	if p := params(t, record, "session/prompt"); len(p) != 2 || !strings.Contains(p[1], "does not parse") {
		t.Errorf("prompts %q", p)
	}
}

// A conflict reports the forced changes; a statement list that does not
// match the text is asked for again, then left out.
func TestControllerConflictAndStaleStatements(t *testing.T) {
	c, h, record := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{
		{Chunks: []string{"<replace_document>SELECT 1;\nSELECT z FROM t;\n</replace_document>"}},
	}})
	h.statements = stmts("SELECT 9;\n") // stale: bqpls has an older text

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql"})
	handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "instruction": "rename"})
	h.next(t, "needText", "")

	current := "SELECT 1;\nSELECT y FROM t;\n"
	handle(c, map[string]any{"op": "merge", "id": 1, "text": current})

	rev := h.next(t, "review", "")
	if rev.Conflict == "" || Apply(current, rev.Forced) != "SELECT 1;\n\nSELECT z\n  FROM t;\n" {
		t.Errorf("review %+v", rev)
	}

	h.mu.Lock()
	calls := h.stmtCalls
	h.mu.Unlock()

	// The brief describes the markers; the query must have none.
	if p := params(t, record, "session/prompt"); calls != 3 || strings.Contains(p[0], markStmt+"SELECT") {
		t.Errorf("%d statement calls; prompt %s", calls, p[0])
	}
}

func TestStatementSpans(t *testing.T) {
	doc := "SELECT 'é😀';\nSELECT 2; SELECT 3\n"
	sts := []lsp.StatementInfo{
		{Text: "SELECT 'é😀'", Range: lsp.Range{End: lsp.Position{Character: 12}}},
		{Text: "SELECT 2", Range: lsp.Range{Start: lsp.Position{Line: 1}, End: lsp.Position{Line: 1, Character: 8}}},
		{Text: "SELECT 3", Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 10}, End: lsp.Position{Line: 1, Character: 18}}},
	}

	spans, ok := statementSpans(doc, sts)
	if !ok || len(spans) != 3 || doc[spans[0].Start:spans[0].End] != "SELECT 'é😀'" || doc[spans[2].Start:spans[2].End] != "SELECT 3" {
		t.Fatalf("spans %v, ok %v", spans, ok)
	}

	if sp, i := statementAt(spans, strings.Index(doc, "; SELECT 3"), Span{}); i != 1 || sp != spans[1] {
		t.Errorf("cursor after SELECT 2: statement %d", i)
	}

	stale := append([]lsp.StatementInfo(nil), sts...)
	stale[1].Text = "SELECT 9"

	if _, ok := statementSpans(doc, stale); ok {
		t.Error("a statement whose text differs was accepted")
	}

	if _, ok := statementSpans(doc, []lsp.StatementInfo{{Range: lsp.Range{Start: lsp.Position{Line: 9}}}}); ok {
		t.Error("a line past the end was accepted")
	}
}

// A 16 MiB query of 100,000 statements converts in linear time (the
// test would take minutes if each position scanned from the start).
func TestStatementSpansLarge(t *testing.T) {
	var b strings.Builder

	sts := make([]lsp.StatementInfo, 0, 100_000)

	for i := range 100_000 {
		line := fmt.Sprintf("SELECT %0150d;\n", i)
		text := line[:len(line)-2]
		sts = append(sts, lsp.StatementInfo{Text: text, Range: lsp.Range{
			Start: lsp.Position{Line: i}, End: lsp.Position{Line: i, Character: len(text)},
		}})
		b.WriteString(line)
	}

	start := time.Now()

	spans, ok := statementSpans(b.String(), sts)
	if !ok || len(spans) != len(sts) {
		t.Fatalf("ok %v, %d spans", ok, len(spans))
	}

	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestByteOffset(t *testing.T) {
	s := "aé😀b"
	for units, want := range map[int]int{0: 0, 1: 1, 2: 3, 4: 7, 5: 8, 99: 8} {
		if got := byteOffset(s, units); got != want {
			t.Errorf("byteOffset(%d) = %d, want %d", units, got, want)
		}
	}

	if got, ok := lspOffset("x\naé😀b", lsp.Position{Line: 1, Character: 4}); !ok || got != 2+7 {
		t.Errorf("lspOffset = %d, %v", got, ok)
	}

	if _, ok := lspOffset("x", lsp.Position{Line: 3}); ok {
		t.Error("a line past the end was accepted")
	}
}

// TestControllerBoxErrorUsesBoxAgent verifies P2-21: when a box targets an
// explicit agent (e.g. "agy") under AgentAuto, auth errors report that
// agent's login hint and exclude it from e.Others.
func TestControllerBoxErrorUsesBoxAgent(t *testing.T) {
	t.Setenv(fakeEnv, "1")

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	writeScript := func(s fakeacp.Script) string {
		p := filepath.Join(t.TempDir(), "script.json")
		b, merr := json.Marshal(s)
		if merr != nil {
			t.Fatal(merr)
		}

		if werr := os.WriteFile(p, b, 0o600); werr != nil {
			t.Fatal(werr)
		}

		return p
	}

	kiroScript := writeScript(fakeacp.Script{})
	agyScript := writeScript(fakeacp.Script{AuthRequired: true})

	svc := NewService(ServiceOptions{Dir: t.TempDir(), Logger: slog.New(slog.DiscardHandler)})
	t.Cleanup(svc.Stop)

	set := DefaultSettings()
	set.Agent = AgentAuto
	set.Agents = map[string]AgentSettings{
		"kiro": {Command: []string{self, "-script", kiroScript, "--"}},
		"agy":  {Command: []string{self, "-script", agyScript, "--"}},
	}
	svc.Configure(set, "")

	h := newHost()
	c := NewController(svc, h, slog.New(slog.DiscardHandler))
	t.Cleanup(c.Close)

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql", "agent": "agy"})

	m := h.next(t, "state", "stopped")
	if m.Error == nil || m.Error.Kind != "auth" {
		t.Fatalf("error = %+v, want auth", m.Error)
	}

	if m.Error.Login != "agy" || !strings.Contains(m.Error.Text, "Antigravity") {
		t.Errorf("wrong agent in auth error: login=%q text=%q", m.Error.Login, m.Error.Text)
	}

	if slices.Contains(m.Error.Others, "agy") || !slices.Contains(m.Error.Others, "kiro") {
		t.Errorf("Others = %q, want kiro without agy", m.Error.Others)
	}
}

// TestControllerCloseDoc verifies P2-23: CloseDoc cancels any active turn,
// clears busy state, and closes any Compose question window for that doc
// while leaving boxes for other documents intact.
func TestControllerCloseDoc(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{{Hang: true}}})

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "file:doc-a"})
	handle(c, map[string]any{"op": "open", "id": 2, "doc": "file:doc-b"})
	h.next(t, "state", "ready")
	h.next(t, "state", "ready")

	handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "instruction": "rewrite"})
	h.next(t, "state", "waiting")

	if !c.Busy() {
		t.Fatal("expected controller to be busy during turn")
	}

	// Simulate an open question window on box 1 as well.
	c.mu.Lock()
	c.boxes[1].asking = true
	c.mu.Unlock()

	c.CloseDoc("file:doc-a")

	if c.Busy() {
		t.Fatal("controller remained busy after CloseDoc")
	}

	select {
	case wmsg := <-h.win:
		if wmsg.Op != "close" || wmsg.ID != 1 {
			t.Fatalf("window msg = %+v, want close id 1", wmsg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CloseDoc did not close asking Compose window")
	}

	c.mu.Lock()
	_, hasA := c.boxes[1]
	_, hasB := c.boxes[2]
	c.mu.Unlock()

	if hasA || !hasB {
		t.Fatalf("boxes after CloseDoc(doc-a): hasA=%v hasB=%v, want false true", hasA, hasB)
	}

	h.quiet(t, 250*time.Millisecond)
}
