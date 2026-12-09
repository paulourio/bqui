package editor

import (
	"encoding/json"
	"testing"
	"time"
)

// TestCatalogSearchDoneReachesPage routes bqpls/catalogSearch frames as bqls
// sends them: only a "done" phase with hits reaches the page, as the app
// message catalogSearchDone with the document's URI, and the notification
// itself never does. A "local" phase and a "done" without hits are the
// controls.
func TestCatalogSearchDoneReachesPage(t *testing.T) {
	h := newHarness(t)
	h.initialize(t) // the page is ready: envelopes flow

	frame := func(phase string, matches int) []byte {
		b, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "bqpls/catalogSearch",
			"params":  map[string]any{"uri": "file:///w/q.sql", "query": "sales.a", "phase": phase, "matches": matches},
		})
		if err != nil {
			t.Fatal(err)
		}

		return b
	}

	h.b.route(frame("local", 2))
	h.b.route(frame("done", 0))
	h.b.route(frame("done", 3))

	if err := h.b.SendApp("sentinel", nil); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(waitTimeout)

	for {
		var got []string

		h.page.mu.Lock()
		for _, e := range h.page.recv {
			var method string
			if e.T == "app" && json.Unmarshal(e.M, &method) == nil && (method == "catalogSearchDone" || method == "sentinel") {
				var p struct {
					URI string `json:"uri"`
				}

				_ = json.Unmarshal(e.P, &p)
				got = append(got, method+" "+p.URI)
			}

			var m rpcMessage
			if e.T == "lsp" && json.Unmarshal(e.M, &m) == nil && m.Method == "bqpls/catalogSearch" {
				t.Errorf("the page received the notification itself: %s", e.M)
			}
		}
		h.page.mu.Unlock()

		if len(got) > 0 && got[len(got)-1] == "sentinel " {
			want := []string{"catalogSearchDone file:///w/q.sql", "sentinel "}
			if len(got) != len(want) || got[0] != want[0] {
				t.Fatalf("app messages %q, want %q", got, want)
			}

			return
		}

		select {
		case <-h.page.notify:
		case <-deadline:
			t.Fatalf("timed out; app messages so far %q", got)
		}
	}
}

func TestCatalogSearchDoneParams(t *testing.T) {
	for _, tc := range []struct {
		params string
		uri    string
		ok     bool
	}{
		{`{"uri":"file:///q.sql","phase":"done","matches":1}`, "file:///q.sql", true},
		{`{"uri":"file:///q.sql","phase":"done","matches":0}`, "", false},
		{`{"uri":"file:///q.sql","phase":"local","matches":5}`, "", false},
		{`{"phase":"done","matches":"x"}`, "", false},
		{`not json`, "", false},
	} {
		uri, ok := catalogSearchDone(json.RawMessage(tc.params))
		if uri != tc.uri || ok != tc.ok {
			t.Errorf("catalogSearchDone(%s) = %q, %v; want %q, %v", tc.params, uri, ok, tc.uri, tc.ok)
		}
	}
}
