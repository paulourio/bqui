package compose

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/fakeacp"
)

func TestCheckDryRunRules(t *testing.T) {
	t.Parallel()

	t.Run("after succeeds skips before", func(t *testing.T) {
		t.Parallel()
		h := newHost()
		h.dryRunFn = func(_ context.Context, _, _ string) (string, error) { return "", nil }

		got := CheckDryRun(t.Context(), h, "file:///q.sql", []StatementPair{{Before: "SELECT 1", After: "SELECT 2"}})
		if got != "" {
			t.Fatalf("got %q, want empty", got)
		}

		if len(h.dryCalls) != 1 {
			t.Errorf("dryCalls = %v, want 1 call (after only)", h.dryCalls)
		}
	})

	t.Run("new rejection when original succeeds", func(t *testing.T) {
		t.Parallel()
		h := newHost()
		h.dryRunFn = func(_ context.Context, _, sql string) (string, error) {
			if strings.Contains(sql, "bad_col") {
				return "Unrecognized name: bad_col", nil
			}

			return "", nil
		}

		got := CheckDryRun(t.Context(), h, "file:///q.sql", []StatementPair{{Before: "SELECT order_id FROM t", After: "SELECT bad_col FROM t"}})
		if got != "Unrecognized name: bad_col" {
			t.Fatalf("got %q", got)
		}

		if len(h.dryCalls) != 2 {
			t.Errorf("dryCalls = %v, want 2 (after then before)", h.dryCalls)
		}
	})

	t.Run("cached before dry run skips before RPC", func(t *testing.T) {
		t.Parallel()
		h := newHost()
		h.dryOK = map[string]bool{"SELECT order_id FROM t": true}
		h.dryRunFn = func(_ context.Context, _, _ string) (string, error) {
			return "Unrecognized name: bad_col", nil
		}

		got := CheckDryRun(t.Context(), h, "file:///q.sql", []StatementPair{{Before: "SELECT order_id FROM t", After: "SELECT bad_col FROM t"}})
		if got != "Unrecognized name: bad_col" {
			t.Fatalf("got %q", got)
		}

		if len(h.dryCalls) != 1 {
			t.Errorf("dryCalls = %v, want 1 (before was cached in bqpls)", h.dryCalls)
		}
	})

	t.Run("empty before (new query) counts as new rejection", func(t *testing.T) {
		t.Parallel()
		h := newHost()
		h.dryRunFn = func(_ context.Context, _, _ string) (string, error) {
			return "Table not found: p.d.missing", nil
		}

		got := CheckDryRun(t.Context(), h, "file:///q.sql", []StatementPair{{Before: "  ", After: "SELECT * FROM `p.d.missing`"}})
		if got != "Table not found: p.d.missing" {
			t.Fatalf("got %q", got)
		}

		if len(h.dryCalls) != 1 {
			t.Errorf("dryCalls = %v, want 1", h.dryCalls)
		}
	})

	t.Run("pre-existing error does not count as new rejection", func(t *testing.T) {
		t.Parallel()
		h := newHost()
		h.dryRunFn = func(_ context.Context, _, _ string) (string, error) {
			return "Table not found: temp_t", nil
		}

		got := CheckDryRun(t.Context(), h, "file:///q.sql", []StatementPair{{Before: "SELECT a FROM temp_t", After: "SELECT a, b FROM temp_t"}})
		if got != "" {
			t.Fatalf("got %q, want empty (pre-existing error)", got)
		}
	})

	t.Run("template tags skipped", func(t *testing.T) {
		t.Parallel()
		h := newHost()
		h.dryRunFn = func(_ context.Context, _, _ string) (string, error) {
			return "Syntax error", nil
		}

		got := CheckDryRun(t.Context(), h, "file:///q.sql", []StatementPair{
			{Before: "SELECT 1 FROM {{ ref('orders') }}", After: "SELECT 2 FROM {{ ref('orders') }}"},
			{Before: "", After: "{% if true %}SELECT 1{% endif %}"},
			{Before: "", After: "{# comment #} SELECT 1"},
		})
		if got != "" || len(h.dryCalls) != 0 {
			t.Fatalf("template tags should be skipped: got=%q calls=%v", got, h.dryCalls)
		}
	})

	t.Run("transport error ignored", func(t *testing.T) {
		t.Parallel()
		h := newHost()
		h.dryRunFn = func(_ context.Context, _, _ string) (string, error) {
			return "", errors.New("connection refused")
		}

		got := CheckDryRun(t.Context(), h, "file:///q.sql", []StatementPair{{Before: "", After: "SELECT 1"}})
		if got != "" {
			t.Fatalf("got %q, want empty on transport error", got)
		}
	})
}

func TestControllerDryRunAndFixFlow(t *testing.T) {
	svc, rec := fakeService(t, "fake", fakeacp.Script{
		Turns: []fakeacp.Turn{
			{Chunks: []string{"<replace_statement>SELECT bad_col FROM orders</replace_statement>"}},
			{Chunks: []string{"<replace_statement>SELECT order_id FROM orders WHERE order_id > 5</replace_statement>"}},
		},
	}, "")

	host := newHost()
	doc := "SELECT order_id FROM orders;\n"
	host.statements = []lsp.StatementInfo{{
		Text:  "SELECT order_id FROM orders",
		Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 27}},
	}}
	host.dryEnabled = true
	host.dryRunFn = func(_ context.Context, _, sql string) (string, error) {
		if strings.Contains(sql, "bad_col") {
			return "Unrecognized name: bad_col at [1:8]", nil
		}

		return "", nil
	}

	ctl := NewController(svc, host, nil)
	defer ctl.Close()

	ctl.Handle(mustJSON(t, request{Op: "open", ID: 1, Doc: "d1", URI: "file:///q.sql"}))
	host.next(t, "state", "ready")

	ctl.Handle(mustJSON(t, request{Op: "send", ID: 1, Doc: "d1", URI: "file:///q.sql", Text: doc, Cursor: 27, Instruction: "filter orders"}))
	host.next(t, "needText", "")

	ctl.Handle(mustJSON(t, request{Op: "merge", ID: 1, Text: doc}))
	rev := host.next(t, "review", "review")
	if !rev.DryRunPending {
		t.Fatal("review did not report DryRunPending=true")
	}

	dr := host.next(t, "dryRun", "")
	if !strings.Contains(dr.DryRunError, "Unrecognized name: bad_col") {
		t.Fatalf("dryRun message = %+v", dr)
	}

	// User clicks Fix: sends BigQuery's message as a follow-up turn.
	ctl.Handle(mustJSON(t, request{Op: "fix", ID: 1, Instruction: dr.DryRunError}))
	host.next(t, "needText", "")
	ctl.Handle(mustJSON(t, request{Op: "merge", ID: 1, Text: doc}))
	rev2 := host.next(t, "review", "review")
	if !rev2.DryRunPending {
		t.Fatal("second review did not report DryRunPending=true")
	}

	dr2 := host.next(t, "dryRun", "")
	if dr2.DryRunError != "" {
		t.Fatalf("fixed query unexpectedly rejected: %+v", dr2)
	}

	// Verify the second prompt carried BigQuery's error message.
	ps := params(t, rec, "session/prompt")
	if len(ps) != 2 || !strings.Contains(ps[1], "Unrecognized name: bad_col") {
		t.Errorf("fix prompt did not carry dry-run error: %v", ps)
	}
}

func TestControllerDryRunCanceledOnDone(t *testing.T) {
	svc, _ := fakeService(t, "fake", fakeacp.Script{
		Turns: []fakeacp.Turn{
			{Chunks: []string{"<replace_statement>SELECT 2</replace_statement>"}},
		},
	}, "")

	started := make(chan struct{})
	canceled := make(chan struct{})
	var once sync.Once

	host := newHost()
	doc := "SELECT 1;\n"
	host.statements = []lsp.StatementInfo{{
		Text:  "SELECT 1",
		Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 8}},
	}}
	host.dryEnabled = true
	host.dryRunFn = func(ctx context.Context, _, _ string) (string, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		close(canceled)

		return "", ctx.Err()
	}

	ctl := NewController(svc, host, nil)
	defer ctl.Close()

	ctl.Handle(mustJSON(t, request{Op: "open", ID: 1, Doc: "d1", URI: "file:///q.sql"}))
	host.next(t, "state", "ready")

	ctl.Handle(mustJSON(t, request{Op: "send", ID: 1, Doc: "d1", URI: "file:///q.sql", Text: doc, Cursor: 8, Instruction: "change to 2"}))
	host.next(t, "needText", "")
	ctl.Handle(mustJSON(t, request{Op: "merge", ID: 1, Text: doc}))
	host.next(t, "review", "review")

	<-started
	ctl.Handle(mustJSON(t, request{Op: "done", ID: 1}))

	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("dry-run context was not canceled on done")
	}
}
