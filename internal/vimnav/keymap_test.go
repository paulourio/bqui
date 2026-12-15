package vimnav

import (
	"strings"
	"testing"
)

func TestCanonicalKeymapsMatchMachineAndBounds(t *testing.T) {
	t.Parallel()

	all := AllVimKeymaps(true, true)
	if len(all) == 0 || len(all) > MaxKeymapEntries {
		t.Fatalf("AllVimKeymaps(true, true) len = %d, want (0, %d]", len(all), MaxKeymapEntries)
	}
	if got := AllVimKeymaps(false, false); len(got) != 0 {
		t.Fatalf("AllVimKeymaps(false, false) = %d entries, want 0", len(got))
	}

	// Verify every <leader> entry in canonicalEntries dispatches the exact
	// LeaderCmd / Action through StepWithLeader (single canonical source check).
	for _, e := range canonicalEntries {
		if e.Context != CtxGlobal || !strings.HasPrefix(e.Keys, PrefixLeader) {
			continue
		}
		rest := strings.TrimPrefix(e.Keys, PrefixLeader)
		keys := []KeyInput{key(",")}
		if rest == PrefixLeader {
			keys = append(keys, key(","))
		} else {
			for _, r := range rest {
				keys = append(keys, key(string(r)))
			}
		}

		var st State
		var act Action
		for _, ev := range keys {
			st, act = StepWithLeader(st, ev, FocusOutline, ",")
		}
		if st.Pending() != "" {
			t.Errorf("%s left pending %q", e.Keys, st.Pending())
		}
		switch e.Keys {
		case "<leader>?":
			if act.Kind != ActionShowWhichKey {
				t.Errorf("%s -> %v, want ActionShowWhichKey", e.Keys, act.Kind)
			}
		case "<leader>f":
			if act.Kind != ActionEnterHints {
				t.Errorf("%s -> %v, want ActionEnterHints", e.Keys, act.Kind)
			}
		default:
			if act.Kind != ActionLeader || act.Leader != e.Leader {
				t.Errorf("%s -> (%v, %q), want (ActionLeader, %q)", e.Keys, act.Kind, act.Leader, e.Leader)
			}
		}
	}
}

func TestWhichKeyItemsAndLocalKeymaps(t *testing.T) {
	t.Parallel()

	rootEd := WhichKeyItems(PrefixLeader, CtxEditorNormal, " ")
	if len(rootEd) == 0 {
		t.Fatal("WhichKeyItems(<leader>, Editor) returned empty")
	}
	hasSearchGroup := false
	hasHopGroup := false
	for _, it := range rootEd {
		if it.Key == "s" && it.IsGroup {
			hasSearchGroup = true
		}
		if it.Key == "h" && it.IsGroup {
			hasHopGroup = true
		}
	}
	if !hasSearchGroup || !hasHopGroup {
		t.Fatalf("Editor <leader> groups missing s=%v or h=%v: %+v", hasSearchGroup, hasHopGroup, rootEd)
	}

	// Hop group is Editor-only and must not appear in Inspector Partitions.
	rootParts := WhichKeyItems(PrefixLeader, CtxInspectorPartitions, " ")
	for _, it := range rootParts {
		if it.Key == "h" && it.IsGroup {
			t.Fatalf("Hop group leaked into Inspector Partitions which-key: %+v", it)
		}
	}

	searchItems := WhichKeyItems(PrefixLeaderS, CtxInspectorPartitions, " ")
	foundSK := false
	for _, it := range searchItems {
		if it.Key == "k" && strings.Contains(it.Label, "Keymaps") {
			foundSK = true
		}
	}
	if !foundSK {
		t.Fatalf("<leader>s which-key items missing 'k -> Search Keymaps': %+v", searchItems)
	}

	localParts := LocalKeymaps(CtxInspectorPartitions, " ")
	if len(localParts) == 0 || len(localParts) > MaxWhichKeyItems {
		t.Fatalf("LocalKeymaps(Partitions) len = %d", len(localParts))
	}
}

func TestEditorPendingPrefixAndSearchKeymaps(t *testing.T) {
	t.Parallel()

	cases := []struct {
		mode, pending, leader, want string
	}{
		{"NORMAL", "␣", " ", PrefixLeader},
		{"NORMAL", "␣s", " ", PrefixLeaderS},
		{"NORMAL", "␣c", " ", PrefixLeaderC},
		{"NORMAL", "␣l", " ", PrefixLeaderL},
		{"NORMAL", "␣h", " ", PrefixLeaderH},
		{"NORMAL", "␣p", " ", ""}, // disambiguates paste; must not open prefix popup
		{"NORMAL", ",s", ",", PrefixLeaderS},
		{"NORMAL", "2g", " ", PrefixG},
		{"NORMAL", "gr", " ", PrefixGR},
		{"WINDOW", "⌃W (hjklw)", " ", PrefixCtrlW},
		{"INSERT", "␣", " ", ""},
	}
	for _, tc := range cases {
		if got := EditorPendingPrefix(tc.mode, tc.pending, tc.leader); got != tc.want {
			t.Errorf("EditorPendingPrefix(%q, %q, %q) = %q, want %q", tc.mode, tc.pending, tc.leader, got, tc.want)
		}
	}

	var items []KeymapItem
	for _, e := range AllVimKeymaps(true, true) {
		items = append(items, KeymapItem{
			Keys:      e.DisplayKeys(" "),
			Desc:      e.Desc,
			Context:   e.Context,
			Group:     e.Group,
			CommandID: cmpOr(string(e.Leader), e.AppCommand, e.EditorAction),
		})
	}
	items = append(items, KeymapItem{
		Keys:      "⌘R",
		Desc:      "Run",
		Context:   "Shortcut",
		Group:     "Command",
		CommandID: "bqui.run",
	})

	// Empty query puts prior context (Partitions) first.
	ranked := SearchKeymaps(items, "", CtxInspectorPartitions, " ")
	if len(ranked) == 0 || ranked[0].Context != CtxInspectorPartitions {
		t.Fatalf("empty query with prior=Partitions put %+v first", ranked[0])
	}

	// Token & leader-alias search finds <leader>sk via "space sk" or "keymaps".
	byAlias := SearchKeymaps(items, "space sk", CtxEditorNormal, " ")
	if len(byAlias) == 0 || byAlias[0].Keys != "␣sk" {
		t.Fatalf("SearchKeymaps('space sk') = %+v, want ␣sk first", byAlias)
	}

	byPartition := SearchKeymaps(items, "partition new query", CtxEditorNormal, " ")
	if len(byPartition) == 0 || byPartition[0].Keys != "Q" {
		t.Fatalf("SearchKeymaps('partition new query') = %+v, want Q first", byPartition)
	}
}

func cmpOr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
