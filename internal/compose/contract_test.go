package compose

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/editor"
)

// jsonKeys returns the JSON keys v marshals to, with every field set.
func jsonKeys(t *testing.T, v any) map[string]bool {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}

	out := map[string]bool{}
	for k := range m {
		out[k] = true
	}

	return out
}

// The page reads Go's messages by field name: every m.x and ch.x in
// bqui-compose.js must be a JSON key of Message and Change.
func TestPageContract(t *testing.T) {
	// The embedded copy the editor serves, so the test runs anywhere.
	page, err := editor.Open("/bqui-compose.js")
	if err != nil {
		t.Fatal(err)
	}

	js := page.Body

	full := Message{
		Op: "x", ID: 1, MergeID: 1, Phase: "x", Agent: "x", Name: "x", Model: "x", Notice: "x", Warning: "x",
		Error: &BoxError{Text: "x"}, Label: "x", ToolStatus: "x", Bytes: 1, Tail: "x", ElapsedS: 1, Text: "x", Summary: "x",
		Changes: []Change{{}}, Forced: []Change{{}}, Conflict: "x", Deleted: true, ParseError: "x", Formatted: true,
		DryRunPending: true, DryRunError: "x",
		ModelID: "x", Effort: "x", Models: []ModelChoice{{}},
	}

	for _, c := range []struct {
		ref  *regexp.Regexp
		keys map[string]bool
	}{
		{regexp.MustCompile(`\bm\.(\w+)`), jsonKeys(t, full)},
		{regexp.MustCompile(`\bch\.(\w+)`), jsonKeys(t, Change{Text: "x", Old: "x", Line: 1, OldLines: 1})},
	} {
		seen := 0

		for _, m := range c.ref.FindAllStringSubmatch(string(js), -1) {
			seen++

			if !c.keys[m[1]] {
				t.Errorf("the page reads %s, which Go never sends (keys %v)", m[0], c.keys)
			}
		}

		if seen == 0 {
			t.Errorf("no %s in the page: the test no longer finds its reads", c.ref)
		}
	}
}

// The page's level picker ranks efforts as Go does: its EFFORTS is
// Efforts.
func TestPageEfforts(t *testing.T) {
	page, err := editor.Open("/bqui-compose.js")
	if err != nil {
		t.Fatal(err)
	}

	m := regexp.MustCompile(`var EFFORTS = \[([^\]]*)\];`).FindSubmatch(page.Body)
	if m == nil {
		t.Fatal("no EFFORTS in the page")
	}

	var got []string
	if err := json.Unmarshal([]byte("["+strings.ReplaceAll(string(m[1]), "'", `"`)+"]"), &got); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(got, Efforts) {
		t.Errorf("page EFFORTS %q, Go Efforts %q", got, Efforts)
	}
}
