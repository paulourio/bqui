package editor

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func jsonKeySet(t *testing.T, v any) map[string]bool {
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

// bqui-align.js and Go agree on the "lineLayout" message: the page sends
// exactly LayoutRequest's keys and reads only LayoutReply's.
func TestLayoutPageContract(t *testing.T) {
	page, err := Open("/bqui-align.js")
	if err != nil {
		t.Fatal(err)
	}

	js := string(page.Body)

	req := regexp.MustCompile(`(?s)app\('lineLayout', \{(.*?)\}\);`).FindStringSubmatch(js)
	if req == nil {
		t.Fatal("no app('lineLayout', {...}) in the page")
	}

	// The literal's own keys: nested objects (an argument's) are dropped.
	top := regexp.MustCompile(`\{[^{}]*\}`).ReplaceAllString(req[1], "")

	sent := map[string]bool{}
	for _, m := range regexp.MustCompile(`(\w+):`).FindAllStringSubmatch(top, -1) {
		sent[m[1]] = true
	}

	want := jsonKeySet(t, LayoutRequest{Doc: "x", Mode: LayoutEnter})
	if !maps.Equal(sent, want) {
		t.Errorf("the page sends %v, Go reads %v", slices.Sorted(maps.Keys(sent)), slices.Sorted(maps.Keys(want)))
	}

	start := strings.Index(js, "function onReply(p) {")
	end := strings.Index(js[max(start, 0):], "\n    }\n")
	if start < 0 || end < 0 {
		t.Fatal("no onReply(p) in the page")
	}

	keys := jsonKeySet(t, LayoutReply{Doc: "x", Stops: []int{1}, Why: "x"})
	reads := regexp.MustCompile(`\bp\.(\w+)`).FindAllStringSubmatch(js[start:start+end], -1)

	if len(reads) == 0 {
		t.Fatal("no p.x in onReply: the test no longer finds its reads")
	}

	for _, m := range reads {
		if !keys[m[1]] {
			t.Errorf("onReply reads %s, which Go never sends", m[0])
		}
	}
}
