//go:build darwin

package ui

import (
	"encoding/json"
	"testing"
)

// Each page message that answers a probe has its own one-report channel,
// a second report waits for no one (it is dropped), and asking for a
// message no probe answers panics: a programming error.
func TestEditorProbeTable(t *testing.T) {
	p := &EditorPane{probes: newProbes()}
	seen := map[chan json.RawMessage]string{}

	for _, key := range probeReplies {
		ch := p.reply(key)
		if other, dup := seen[ch]; dup || cap(ch) != 1 {
			t.Errorf("%s: channel shared with %q or capacity %d, want its own with room for 1", key, other, cap(ch))
		}

		seen[ch] = key

		deliverProbe(ch, json.RawMessage(`1`))
		deliverProbe(ch, json.RawMessage(`2`)) // nobody waits: dropped

		if got := string(<-ch); got != "1" || len(ch) != 0 {
			t.Errorf("%s: got report %s with %d left, want the first and none left", key, got, len(ch))
		}
	}

	defer func() {
		if recover() == nil {
			t.Error("reply of an unknown message did not panic")
		}
	}()

	p.reply("noSuchProbe")
}
