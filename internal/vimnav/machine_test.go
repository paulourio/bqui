package vimnav

import (
	"testing"
	"unicode/utf8"
)

func key(ch string) KeyInput {
	return KeyInput{Char: ch}
}

func ctrl(ch string) KeyInput {
	return KeyInput{Char: ch, Ctrl: true}
}

func stepSeq(st State, focus FocusKind, keys ...KeyInput) (State, Action) {
	var act Action
	for _, ev := range keys {
		st, act = Step(st, ev, focus)
	}
	return st, act
}

func TestModeLabel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mode Mode
		want string
	}{
		{ModeNormal, "NORMAL"},
		{ModeVisualGrid, "VISUAL"},
		{ModeHints, "HINTS"},
		{Mode(99), ""},
	}
	for _, tc := range tests {
		if got := tc.mode.Label(); got != tc.want {
			t.Errorf("Mode(%d).Label() = %q, want %q", tc.mode, got, tc.want)
		}
	}
}

func TestStateImmutabilityAndEnterHintsBounds(t *testing.T) {
	t.Parallel()

	var zero State
	if zero.Mode() != ModeNormal || zero.Pending() != "" || zero.HintTyped() != "" {
		t.Fatalf("zero State unexpected: mode=%v pending=%q hintTyped=%q",
			zero.Mode(), zero.Pending(), zero.HintTyped())
	}

	// Empty labels keeps ModeNormal instead of trapping in empty ModeHints.
	if st := zero.EnterHints(nil); st.Mode() != ModeNormal {
		t.Fatalf("EnterHints(nil) mode = %v, want ModeNormal", st.Mode())
	}

	// Caller slice mutation must not affect immutable State.
	labels := []string{"a", "s", "d"}
	st := zero.EnterHints(labels)
	labels[0] = "z"
	next, act := Step(st, key("a"), FocusGrid)
	if act.Kind != ActionActivateHint || act.HintIndex != 0 || next.Mode() != ModeNormal {
		t.Fatalf("mutated caller slice affected State: next=%v act=%+v", next.Mode(), act)
	}
	// Original state st must remain untouched.
	if st.Mode() != ModeHints || st.HintTyped() != "" {
		t.Fatalf("Step mutated original State value: mode=%v typed=%q", st.Mode(), st.HintTyped())
	}

	// EnterHints caps labels at MaxHintTargets.
	huge := make([]string, MaxHintTargets+50)
	for i := range huge {
		huge[i] = "x"
	}
	huge[MaxHintTargets-1] = "ok"
	huge[MaxHintTargets] = "over"
	capped := zero.EnterHints(huge)
	_, actOK := stepSeq(capped, FocusGrid, key("o"), key("k"))
	if actOK.Kind != ActionActivateHint || actOK.HintIndex != MaxHintTargets-1 {
		t.Fatalf("last allowed target failed: %+v", actOK)
	}
	stO, actO := Step(capped, key("o"), FocusGrid)
	if actO.Kind != ActionUpdateHints || stO.Mode() != ModeHints {
		t.Fatalf("prefix 'o' failed: mode=%v act=%+v", stO.Mode(), actO)
	}
	stOver, actOver := Step(stO, key("v"), FocusGrid)
	if actOver.Kind != ActionCancelHints || stOver.Mode() != ModeNormal {
		t.Fatalf("target past MaxHintTargets was not capped: mode=%v act=%+v", stOver.Mode(), actOver)
	}

	// Reset clears pending/mode/hintTyped.
	stPending, _ := Step(zero, key("5"), FocusGrid)
	if stPending.Pending() != "5" {
		t.Fatalf("Pending = %q, want 5", stPending.Pending())
	}
	reset := stPending.Reset()
	if reset.Mode() != ModeNormal || reset.Pending() != "" || reset.HintTyped() != "" {
		t.Fatalf("Reset did not clear State: mode=%v pending=%q typed=%q",
			reset.Mode(), reset.Pending(), reset.HintTyped())
	}
}

func TestNegativeControls(t *testing.T) {
	t.Parallel()

	t.Run("cmd_and_alt_ignored_everywhere", func(t *testing.T) {
		t.Parallel()

		focuses := []FocusKind{
			FocusNone, FocusTextInput, FocusEditor, FocusVimEditor,
			FocusGrid, FocusTable, FocusOutline, FocusCanvas,
		}
		states := []State{
			{},
			{mode: ModeVisualGrid},
			(State{}).EnterHints([]string{"a", "s"}),
		}
		events := []KeyInput{
			{Char: "c", Cmd: true},
			{Char: "d", Cmd: true},
			{Char: "j", Alt: true},
			{Escape: true, Cmd: true},
			{Escape: true, Alt: true},
			{Char: "w", Ctrl: true, Cmd: true},
			{Char: "w", Ctrl: true, Alt: true},
		}
		for _, f := range focuses {
			for _, st := range states {
				for _, ev := range events {
					next, act := Step(st, ev, f)
					if act.Kind != ActionNone {
						t.Errorf("focus=%d mode=%v ev=%+v: got %v, want ActionNone", f, st.Mode(), ev, act.Kind)
					}
					if next.Mode() != st.Mode() || next.Pending() != st.Pending() || next.HintTyped() != st.HintTyped() {
						t.Errorf("focus=%d ev=%+v mutated state", f, ev)
					}
				}
			}
		}
	})

	t.Run("focus_text_input_only_escape_blurs", func(t *testing.T) {
		t.Parallel()

		ignored := []KeyInput{
			key("j"), key("k"), key("f"), key("/"), key("1"),
			key("g"), key("v"), key("y"), key("o"), key("i"),
			{Enter: true},
			{Backspace: true},
			ctrl("w"), ctrl("d"), ctrl("u"),
		}
		var st State
		for _, ev := range ignored {
			next, act := Step(st, ev, FocusTextInput)
			if act.Kind != ActionNone || next.Pending() != "" {
				t.Errorf("FocusTextInput ev=%+v: got act=%v pending=%q, want ActionNone", ev, act.Kind, next.Pending())
			}
		}
		for _, esc := range []KeyInput{{Escape: true}, {Escape: true, Ctrl: true}} {
			next, act := Step(st, esc, FocusTextInput)
			if act.Kind != ActionBlurInput || next.Mode() != ModeNormal {
				t.Fatalf("FocusTextInput %+v: got (%v, %+v), want (ModeNormal, ActionBlurInput)", esc, next.Mode(), act)
			}
		}
	})

	t.Run("focus_editor_ignores_plain_keys_allows_ctrl_w", func(t *testing.T) {
		t.Parallel()

		ignored := []KeyInput{
			key("j"), key("k"), key("h"), key("l"), key("f"),
			key("/"), key("g"), key("G"), key("v"), key("y"),
			key("1"), key("0"), key("$"),
			{Escape: true},
			{Enter: true},
			ctrl("d"), ctrl("u"),
		}
		var st State
		for _, ev := range ignored {
			next, act := Step(st, ev, FocusEditor)
			if act.Kind != ActionNone || next.Pending() != "" {
				t.Errorf("FocusEditor ev=%+v: got act=%v pending=%q, want ActionNone", ev, act.Kind, next.Pending())
			}
		}

		// Ctrl+W chord works from FocusEditor.
		st, act := Step(st, ctrl("w"), FocusEditor)
		if act.Kind != ActionConsume || st.Pending() == "" {
			t.Fatalf("FocusEditor Ctrl+W: got act=%v pending=%q", act.Kind, st.Pending())
		}
		st, act = Step(st, key("j"), FocusEditor)
		if act.Kind != ActionFocusPane || act.Dir != DirDown || st.Pending() != "" {
			t.Fatalf("FocusEditor Ctrl+W j: got act=%+v pending=%q", act, st.Pending())
		}

		// Ctrl+W followed by Escape cancels cleanly.
		st, _ = Step(State{}, ctrl("w"), FocusEditor)
		st, act = Step(st, KeyInput{Escape: true}, FocusEditor)
		if act.Kind != ActionConsume || st.Pending() != "" {
			t.Fatalf("FocusEditor Ctrl+W Esc: got act=%+v pending=%q", act, st.Pending())
		}
	})

	t.Run("focus_vim_editor_passes_all_keys_except_hints", func(t *testing.T) {
		t.Parallel()

		keys := []KeyInput{
			key("j"), key("k"), key("h"), key("l"), key("f"),
			key("/"), key("g"), key("G"), key("v"), key("y"),
			key("1"), key("0"), key("$"),
			{Escape: true},
			{Escape: true, Ctrl: true},
			{Enter: true},
			{Backspace: true},
			ctrl("w"),
			{Char: "\x17", Ctrl: true},
			ctrl("d"), ctrl("u"),
		}
		var st State
		for _, ev := range keys {
			next, act := Step(st, ev, FocusVimEditor)
			if act.Kind != ActionNone || next.Pending() != "" || next.Mode() != ModeNormal {
				t.Errorf("FocusVimEditor ev=%+v: got mode=%v act=%v pending=%q, want ActionNone",
					ev, next.Mode(), act.Kind, next.Pending())
			}
		}

		// Even with an existing pending Ctrl+W state, FocusVimEditor yields immediately.
		pendingW, _ := Step(State{}, ctrl("w"), FocusGrid)
		next, act := Step(pendingW, key("j"), FocusVimEditor)
		if act.Kind != ActionNone || next.Pending() != pendingW.Pending() {
			t.Fatalf("FocusVimEditor with pending Ctrl+W: got (%q, %+v), want untouched ActionNone",
				next.Pending(), act)
		}

		// ModeHints still processes keys while FocusVimEditor holds focus.
		hints := (State{}).EnterHints([]string{"a", "s"})
		afterHit, actHit := Step(hints, key("s"), FocusVimEditor)
		if actHit.Kind != ActionActivateHint || actHit.HintIndex != 1 || afterHit.Mode() != ModeNormal {
			t.Fatalf("FocusVimEditor ModeHints 's': got (%v, %+v)", afterHit.Mode(), actHit)
		}
		afterEsc, actEsc := Step(hints, KeyInput{Escape: true, Ctrl: true}, FocusVimEditor)
		if actEsc.Kind != ActionCancelHints || afterEsc.Mode() != ModeNormal {
			t.Fatalf("FocusVimEditor ModeHints Ctrl+[: got (%v, %+v)", afterEsc.Mode(), actEsc)
		}
	})

	t.Run("ctrl_bracket_acts_as_escape", func(t *testing.T) {
		t.Parallel()

		ctrlEsc := KeyInput{Escape: true, Ctrl: true}

		// Exits ModeVisualGrid.
		vis, _ := Step(State{}, key("v"), FocusGrid)
		st, act := Step(vis, ctrlEsc, FocusGrid)
		if st.Mode() != ModeNormal || act != (Action{Kind: ActionToggleVisual, Extend: false}) {
			t.Fatalf("visual Ctrl+[: got (%v, %+v)", st.Mode(), act)
		}

		// Clears pending count/prefix in ModeNormal.
		pending, _ := stepSeq(State{}, FocusGrid, key("5"), key("g"))
		st, act = Step(pending, ctrlEsc, FocusGrid)
		if act.Kind != ActionConsume || st.Pending() != "" {
			t.Fatalf("pending 5g Ctrl+[: got (%q, %+v)", st.Pending(), act)
		}

		// Cancels pending Ctrl+W.
		pendingW, _ := Step(State{}, ctrl("w"), FocusGrid)
		st, act = Step(pendingW, ctrlEsc, FocusGrid)
		if act.Kind != ActionConsume || st.Pending() != "" {
			t.Fatalf("pending Ctrl+W Ctrl+[: got (%q, %+v)", st.Pending(), act)
		}

		// Cancels ModeHints.
		hints := (State{}).EnterHints([]string{"a", "s"})
		st, act = Step(hints, ctrlEsc, FocusGrid)
		if act.Kind != ActionCancelHints || st.Mode() != ModeNormal {
			t.Fatalf("hints Ctrl+[: got (%v, %+v)", st.Mode(), act)
		}

		// Clean ModeNormal returns ActionFocusEditor so Esc/Ctrl+[ returns quickly to the editor.
		st, act = Step(State{}, ctrlEsc, FocusGrid)
		if act.Kind != ActionFocusEditor || st.Mode() != ModeNormal {
			t.Fatalf("clean normal Ctrl+[: got (%v, %+v)", st.Mode(), act)
		}
	})

	t.Run("focus_none_rejects_pane_motions", func(t *testing.T) {
		t.Parallel()

		ignored := []KeyInput{
			key("j"), key("k"), key("h"), key("l"), key("w"), key("b"),
			key("0"), key("$"), key("G"), key("v"), key("y"), key("Y"),
			key("o"), key("i"), key("+"), key("-"),
			{Enter: true},
			ctrl("d"), ctrl("u"),
		}
		for _, ev := range ignored {
			_, act := Step(State{}, ev, FocusNone)
			if act.Kind != ActionNone {
				t.Errorf("FocusNone ev=%+v: got %v, want ActionNone", ev, act.Kind)
			}
		}
	})

	t.Run("fluid_editor_return_and_ctrl_hjkl", func(t *testing.T) {
		t.Parallel()

		// 'e' and clean Escape return straight to the SQL editor from GUI panes or FocusNone.
		for _, focus := range []FocusKind{FocusGrid, FocusTable, FocusOutline, FocusCanvas, FocusNone} {
			for _, ev := range []KeyInput{key("e"), {Escape: true}} {
				st, act := Step(State{}, ev, focus)
				if act.Kind != ActionFocusEditor || st.Mode() != ModeNormal {
					t.Errorf("focus=%v ev=%+v: got (%v, %+v), want ActionFocusEditor", focus, ev, st.Mode(), act)
				}
			}
		}

		// Ctrl+H/J/K/L switch panes symmetrically from GUI panes and FocusNone.
		dirs := []struct {
			ch  string
			dir PaneDir
		}{{"h", DirLeft}, {"j", DirDown}, {"k", DirUp}, {"l", DirRight}}
		for _, focus := range []FocusKind{FocusGrid, FocusOutline, FocusNone} {
			for _, tc := range dirs {
				st, act := Step(State{}, ctrl(tc.ch), focus)
				if act.Kind != ActionFocusPane || act.Dir != tc.dir || act.Count != 1 || st.Pending() != "" {
					t.Errorf("focus=%v Ctrl+%s: got (%q, %+v), want ActionFocusPane %v", focus, tc.ch, st.Pending(), act, tc.dir)
				}
			}
		}

		// Ctrl+H/J/K/L are NOT hijacked in FocusEditor (editor=false), FocusVimEditor, or FocusTextInput.
		for _, focus := range []FocusKind{FocusEditor, FocusVimEditor, FocusTextInput} {
			for _, tc := range dirs {
				_, act := Step(State{}, ctrl(tc.ch), focus)
				if act.Kind != ActionNone {
					t.Errorf("focus=%v Ctrl+%s: got %v, want ActionNone", focus, tc.ch, act.Kind)
				}
			}
		}
	})
}

func TestModeHintsFlow(t *testing.T) {
	t.Parallel()

	dvorakLabels := AssignHints(15, "aoeuidhtns")
	// 10-letter alphabet with 15 targets reserves "a" -> 9 single-char ("o".."s") + 6 two-char ("aa".."ai").
	start := (State{}).EnterHints(dvorakLabels)

	t.Run("single_char_fires_immediately", func(t *testing.T) {
		t.Parallel()

		st, act := Step(start, key("o"), FocusGrid)
		if act.Kind != ActionActivateHint || act.HintIndex != 0 || act.HintTyped != "o" {
			t.Fatalf("got act=%+v, want ActionActivateHint idx=0", act)
		}
		if st.Mode() != ModeNormal || st.HintTyped() != "" {
			t.Fatalf("expected ModeNormal after activate, got mode=%v typed=%q", st.Mode(), st.HintTyped())
		}
	})

	t.Run("multi_char_narrow_backspace_and_activate_case_insensitive", func(t *testing.T) {
		t.Parallel()

		st, act := Step(start, key("A"), FocusTextInput) // works even when focus is TextInput
		if act.Kind != ActionUpdateHints || act.HintTyped != "a" || st.Mode() != ModeHints || st.HintTyped() != "a" {
			t.Fatalf("after 'A': st=(%v,%q) act=%+v", st.Mode(), st.HintTyped(), act)
		}
		if st.Pending() != "" {
			t.Fatalf("Pending() in ModeHints = %q, want empty", st.Pending())
		}

		// Backspace trims last rune.
		st, act = Step(st, KeyInput{Backspace: true}, FocusTextInput)
		if act.Kind != ActionUpdateHints || act.HintTyped != "" || st.HintTyped() != "" || st.Mode() != ModeHints {
			t.Fatalf("after Backspace: st=(%v,%q) act=%+v", st.Mode(), st.HintTyped(), act)
		}

		// Backspace on empty stays in ModeHints cleanly.
		st, act = Step(st, KeyInput{Backspace: true}, FocusTextInput)
		if act.Kind != ActionUpdateHints || act.HintTyped != "" || st.Mode() != ModeHints {
			t.Fatalf("after second Backspace: st=(%v,%q) act=%+v", st.Mode(), st.HintTyped(), act)
		}

		// Type "ae" -> activates index 11 ("ae").
		st, act = stepSeq(st, FocusEditor, key("a"), key("E"))
		if act.Kind != ActionActivateHint || act.HintIndex != 11 || st.Mode() != ModeNormal {
			t.Fatalf("after 'aE': st=%v act=%+v", st.Mode(), act)
		}
	})

	t.Run("no_match_escape_enter_and_ctrl", func(t *testing.T) {
		t.Parallel()

		st, act := Step(start, key("z"), FocusGrid)
		if act.Kind != ActionCancelHints || st.Mode() != ModeNormal {
			t.Fatalf("no-match 'z': got (%v, %+v)", st.Mode(), act)
		}

		st, act = Step(start, KeyInput{Escape: true}, FocusGrid)
		if act.Kind != ActionCancelHints || st.Mode() != ModeNormal {
			t.Fatalf("Escape: got (%v, %+v)", st.Mode(), act)
		}

		st, act = Step(start, KeyInput{Enter: true}, FocusGrid)
		if act.Kind != ActionCancelHints || st.Mode() != ModeNormal {
			t.Fatalf("Enter: got (%v, %+v)", st.Mode(), act)
		}

		// Ctrl chords pass through without canceling hints.
		st, act = Step(start, ctrl(";"), FocusGrid)
		if act.Kind != ActionNone || st.Mode() != ModeHints {
			t.Fatalf("Ctrl+; in hints: got (%v, %+v)", st.Mode(), act)
		}

		// Empty non-printable event passes through.
		st, act = Step(start, KeyInput{}, FocusGrid)
		if act.Kind != ActionNone || st.Mode() != ModeHints {
			t.Fatalf("empty key in hints: got (%v, %+v)", st.Mode(), act)
		}
	})

	t.Run("hint_typed_bounded_by_max_pending_runes", func(t *testing.T) {
		t.Parallel()

		st := (State{}).EnterHints([]string{"abcdefghij"})
		for i := range MaxPendingRunes {
			var act Action
			st, act = Step(st, key(string(byte('a'+i))), FocusGrid)
			if act.Kind != ActionUpdateHints || st.Mode() != ModeHints {
				t.Fatalf("step %d: expected ActionUpdateHints, got (%v, %+v)", i, st.Mode(), act)
			}
		}
		st, act := Step(st, key("i"), FocusGrid)
		if act.Kind != ActionCancelHints || st.Mode() != ModeNormal {
			t.Fatalf("exceeding MaxPendingRunes did not cancel: (%v, %+v)", st.Mode(), act)
		}
	})
}

func TestCountsClampingAndPendingBounds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		digits    string
		motion    KeyInput
		wantKind  ActionKind
		wantDRow  int
		wantCount int
	}{
		{name: "single_digit", digits: "1", motion: key("j"), wantKind: ActionMove, wantDRow: 1, wantCount: 1},
		{name: "zero_extends_count", digits: "10", motion: key("k"), wantKind: ActionMove, wantDRow: -10, wantCount: 10},
		{name: "near_max", digits: "9999", motion: key("j"), wantKind: ActionMove, wantDRow: 9999, wantCount: 9999},
		{name: "at_max", digits: "10000", motion: key("j"), wantKind: ActionMove, wantDRow: MaxCount, wantCount: MaxCount},
		{name: "above_max_clamped", digits: "10001", motion: key("j"), wantKind: ActionMove, wantDRow: MaxCount, wantCount: MaxCount},
		{name: "huge_digits_clamped", digits: "999999999999", motion: key("k"), wantKind: ActionMove, wantDRow: -MaxCount, wantCount: MaxCount},
		{name: "count_ctrl_d", digits: "3", motion: ctrl("d"), wantKind: ActionPage, wantDRow: 3, wantCount: 3},
		{name: "count_ctrl_u", digits: "2", motion: ctrl("u"), wantKind: ActionPage, wantDRow: -2, wantCount: 2},
		{name: "count_G", digits: "42", motion: key("G"), wantKind: ActionEdge, wantDRow: 0, wantCount: 42},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var st State
			for i := range len(tc.digits) {
				var act Action
				st, act = Step(st, key(tc.digits[i:i+1]), FocusGrid)
				if act.Kind != ActionConsume {
					t.Fatalf("digit %q: got %v, want ActionConsume", tc.digits[i], act.Kind)
				}
				if n := utf8.RuneCountInString(st.Pending()); n > MaxPendingRunes {
					t.Fatalf("Pending()=%q has %d runes > MaxPendingRunes (%d)", st.Pending(), n, MaxPendingRunes)
				}
			}
			st, act := Step(st, tc.motion, FocusGrid)
			if act.Kind != tc.wantKind || act.DRow != tc.wantDRow || act.Count != tc.wantCount {
				t.Fatalf("got act=%+v, want kind=%v DRow=%d Count=%d", act, tc.wantKind, tc.wantDRow, tc.wantCount)
			}
			if st.Pending() != "" {
				t.Fatalf("Pending not cleared after motion: %q", st.Pending())
			}
		})
	}

	t.Run("pending_cleared_on_invalid_and_escape", func(t *testing.T) {
		t.Parallel()

		st, _ := stepSeq(State{}, FocusGrid, key("5"), key("g"))
		if st.Pending() != "5g" {
			t.Fatalf("Pending = %q, want 5g", st.Pending())
		}
		st, act := Step(st, key("z"), FocusGrid)
		if act.Kind != ActionConsume || st.Pending() != "" {
			t.Fatalf("invalid follow-up '5gz': act=%+v pending=%q", act, st.Pending())
		}

		st, _ = stepSeq(State{}, FocusGrid, key("9"), key("9"))
		st, act = Step(st, KeyInput{Escape: true}, FocusGrid)
		if act.Kind != ActionConsume || st.Pending() != "" {
			t.Fatalf("Escape after count: act=%+v pending=%q", act, st.Pending())
		}

		// Max count + Ctrl+W stays within MaxPendingRunes.
		st, _ = stepSeq(State{}, FocusGrid, key("9"), key("9"), key("9"), key("9"), key("9"), ctrl("w"))
		if n := utf8.RuneCountInString(st.Pending()); n == 0 || n > MaxPendingRunes {
			t.Fatalf("Pending=%q rune len=%d out of (0, %d]", st.Pending(), n, MaxPendingRunes)
		}
	})
}

func TestGridVisualAndTableMotions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		focus FocusKind
		keys  []KeyInput
		want  Action
	}{
		{name: "grid_j", focus: FocusGrid, keys: []KeyInput{key("j")}, want: Action{Kind: ActionMove, DRow: 1, Count: 1}},
		{name: "grid_k", focus: FocusGrid, keys: []KeyInput{key("k")}, want: Action{Kind: ActionMove, DRow: -1, Count: 1}},
		{name: "grid_h", focus: FocusGrid, keys: []KeyInput{key("h")}, want: Action{Kind: ActionMove, DCol: -1, Count: 1}},
		{name: "grid_l", focus: FocusGrid, keys: []KeyInput{key("l")}, want: Action{Kind: ActionMove, DCol: 1, Count: 1}},
		{name: "grid_w", focus: FocusGrid, keys: []KeyInput{key("w")}, want: Action{Kind: ActionMove, DCol: 1, Count: 1}},
		{name: "grid_b", focus: FocusGrid, keys: []KeyInput{key("b")}, want: Action{Kind: ActionMove, DCol: -1, Count: 1}},
		{name: "grid_3w", focus: FocusGrid, keys: []KeyInput{key("3"), key("w")}, want: Action{Kind: ActionMove, DCol: 3, Count: 3}},
		{name: "grid_0", focus: FocusGrid, keys: []KeyInput{key("0")}, want: Action{Kind: ActionEdge, Horizontal: true, End: false}},
		{name: "grid_dollar", focus: FocusGrid, keys: []KeyInput{key("$")}, want: Action{Kind: ActionEdge, Horizontal: true, End: true}},
		{name: "grid_gg", focus: FocusGrid, keys: []KeyInput{key("g"), key("g")}, want: Action{Kind: ActionEdge, Horizontal: false, End: false}},
		{name: "grid_5gg", focus: FocusGrid, keys: []KeyInput{key("5"), key("g"), key("g")}, want: Action{Kind: ActionEdge, Horizontal: false, End: false, Count: 5}},
		{name: "grid_G", focus: FocusGrid, keys: []KeyInput{key("G")}, want: Action{Kind: ActionEdge, Horizontal: false, End: true}},
		{name: "grid_ctrl_d", focus: FocusGrid, keys: []KeyInput{ctrl("d")}, want: Action{Kind: ActionPage, DRow: 1, Count: 1}},
		{name: "grid_ctrl_u", focus: FocusGrid, keys: []KeyInput{ctrl("u")}, want: Action{Kind: ActionPage, DRow: -1, Count: 1}},
		{name: "grid_yy", focus: FocusGrid, keys: []KeyInput{key("y"), key("y")}, want: Action{Kind: ActionCopy, WholeRow: true, Count: 1}},
		{name: "grid_2yy", focus: FocusGrid, keys: []KeyInput{key("2"), key("y"), key("y")}, want: Action{Kind: ActionCopy, WholeRow: true, Count: 2}},
		{name: "grid_Y", focus: FocusGrid, keys: []KeyInput{key("Y")}, want: Action{Kind: ActionCopy, WholeRow: false, Count: 1}},
		{name: "grid_slash", focus: FocusGrid, keys: []KeyInput{key("/")}, want: Action{Kind: ActionFocusFilter}},
		{name: "grid_enter", focus: FocusGrid, keys: []KeyInput{{Enter: true}}, want: Action{Kind: ActionOpen}},
		{name: "grid_o", focus: FocusGrid, keys: []KeyInput{key("o")}, want: Action{Kind: ActionOpen}},
		{name: "grid_f", focus: FocusGrid, keys: []KeyInput{key("f")}, want: Action{Kind: ActionEnterHints}},
		{name: "table_j", focus: FocusTable, keys: []KeyInput{key("j")}, want: Action{Kind: ActionMove, DRow: 1, Count: 1}},
		{name: "table_0", focus: FocusTable, keys: []KeyInput{key("0")}, want: Action{Kind: ActionEdge, Horizontal: true, End: false}},
		{name: "table_dollar", focus: FocusTable, keys: []KeyInput{key("$")}, want: Action{Kind: ActionEdge, Horizontal: true, End: true}},
		{name: "table_v_consumed", focus: FocusTable, keys: []KeyInput{key("v")}, want: Action{Kind: ActionConsume}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, act := stepSeq(State{}, tc.focus, tc.keys...)
			if act != tc.want {
				t.Fatalf("got %+v, want %+v", act, tc.want)
			}
		})
	}

	t.Run("visual_grid_lifecycle", func(t *testing.T) {
		t.Parallel()

		st, act := Step(State{}, key("v"), FocusGrid)
		if st.Mode() != ModeVisualGrid || act != (Action{Kind: ActionToggleVisual, Extend: true}) {
			t.Fatalf("enter visual: mode=%v act=%+v", st.Mode(), act)
		}

		// Motions extend selection and keep ModeVisualGrid.
		st, act = stepSeq(st, FocusGrid, key("2"), key("l"))
		if st.Mode() != ModeVisualGrid || act != (Action{Kind: ActionMove, DCol: 2, Count: 2, Extend: true}) {
			t.Fatalf("visual 2l: mode=%v act=%+v", st.Mode(), act)
		}
		st, act = stepSeq(st, FocusGrid, key("g"), key("g"))
		if st.Mode() != ModeVisualGrid || act != (Action{Kind: ActionEdge, Extend: true}) {
			t.Fatalf("visual gg: mode=%v act=%+v", st.Mode(), act)
		}
		st, act = Step(st, ctrl("d"), FocusGrid)
		if st.Mode() != ModeVisualGrid || act != (Action{Kind: ActionPage, DRow: 1, Count: 1, Extend: true}) {
			t.Fatalf("visual Ctrl+D: mode=%v act=%+v", st.Mode(), act)
		}

		// y in ModeVisualGrid copies range immediately and exits to ModeNormal.
		afterYank, act := Step(st, key("y"), FocusGrid)
		if afterYank.Mode() != ModeNormal || act != (Action{Kind: ActionCopy, WholeRow: false, Count: 1}) {
			t.Fatalf("visual y: mode=%v act=%+v", afterYank.Mode(), act)
		}

		// v toggles off.
		afterV, act := Step(st, key("v"), FocusGrid)
		if afterV.Mode() != ModeNormal || act != (Action{Kind: ActionToggleVisual, Extend: false}) {
			t.Fatalf("visual v off: mode=%v act=%+v", afterV.Mode(), act)
		}

		// Esc exits ModeVisualGrid.
		afterEsc, act := Step(st, KeyInput{Escape: true}, FocusGrid)
		if afterEsc.Mode() != ModeNormal || act != (Action{Kind: ActionToggleVisual, Extend: false}) {
			t.Fatalf("visual Esc: mode=%v act=%+v", afterEsc.Mode(), act)
		}
	})
}

func TestOutlineAndCanvasActions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		focus FocusKind
		keys  []KeyInput
		want  Action
	}{
		{name: "outline_expand", focus: FocusOutline, keys: []KeyInput{key("l")}, want: Action{Kind: ActionExpand}},
		{name: "outline_collapse", focus: FocusOutline, keys: []KeyInput{key("h")}, want: Action{Kind: ActionCollapseOrParent}},
		{name: "outline_insert_ref", focus: FocusOutline, keys: []KeyInput{key("i")}, want: Action{Kind: ActionInsertRef}},
		{name: "outline_new_query", focus: FocusOutline, keys: []KeyInput{{Char: "%", Shift: true}}, want: Action{Kind: ActionNewQuery}},
		{name: "outline_new_folder", focus: FocusOutline, keys: []KeyInput{{Char: "A", Shift: true}}, want: Action{Kind: ActionNewFolder}},
		{name: "outline_rename", focus: FocusOutline, keys: []KeyInput{key("r")}, want: Action{Kind: ActionRename}},
		{name: "outline_delete_dd", focus: FocusOutline, keys: []KeyInput{key("d"), key("d")}, want: Action{Kind: ActionDelete}},
		{name: "outline_d_other_cancels", focus: FocusOutline, keys: []KeyInput{key("d"), key("j")}, want: Action{Kind: ActionConsume}},
		{name: "grid_i_consumed", focus: FocusGrid, keys: []KeyInput{key("i")}, want: Action{Kind: ActionConsume}},
		{name: "grid_percent_consumed", focus: FocusGrid, keys: []KeyInput{{Char: "%", Shift: true}}, want: Action{Kind: ActionConsume}},
		{name: "grid_dd_consumed", focus: FocusGrid, keys: []KeyInput{key("d")}, want: Action{Kind: ActionConsume}},
		{name: "outline_j", focus: FocusOutline, keys: []KeyInput{key("j")}, want: Action{Kind: ActionMove, DRow: 1, Count: 1}},
		{name: "outline_open", focus: FocusOutline, keys: []KeyInput{key("o")}, want: Action{Kind: ActionOpen}},
		{name: "outline_v_consumed", focus: FocusOutline, keys: []KeyInput{key("v")}, want: Action{Kind: ActionConsume}},
		{name: "outline_w_consumed", focus: FocusOutline, keys: []KeyInput{key("w")}, want: Action{Kind: ActionConsume}},
		{name: "outline_zero_consumed", focus: FocusOutline, keys: []KeyInput{key("0")}, want: Action{Kind: ActionConsume}},
		{name: "canvas_zoom_in_plus", focus: FocusCanvas, keys: []KeyInput{key("+")}, want: Action{Kind: ActionZoom, ZoomDelta: 1, Count: 1}},
		{name: "canvas_zoom_in_eq", focus: FocusCanvas, keys: []KeyInput{key("=")}, want: Action{Kind: ActionZoom, ZoomDelta: 1, Count: 1}},
		{name: "canvas_zoom_in_count", focus: FocusCanvas, keys: []KeyInput{key("3"), key("+")}, want: Action{Kind: ActionZoom, ZoomDelta: 3, Count: 3}},
		{name: "canvas_zoom_out", focus: FocusCanvas, keys: []KeyInput{key("-")}, want: Action{Kind: ActionZoom, ZoomDelta: -1, Count: 1}},
		{name: "canvas_zoom_reset", focus: FocusCanvas, keys: []KeyInput{key("0")}, want: Action{Kind: ActionZoom, ZoomDelta: 0}},
		{name: "canvas_count_with_zero_moves", focus: FocusCanvas, keys: []KeyInput{key("1"), key("0"), key("j")}, want: Action{Kind: ActionMove, DRow: 10, Count: 10}},
		{name: "canvas_pan_left", focus: FocusCanvas, keys: []KeyInput{key("h")}, want: Action{Kind: ActionMove, DCol: -1, Count: 1}},
		{name: "canvas_pan_right", focus: FocusCanvas, keys: []KeyInput{key("l")}, want: Action{Kind: ActionMove, DCol: 1, Count: 1}},
		{name: "grid_plus_consumed", focus: FocusGrid, keys: []KeyInput{key("+")}, want: Action{Kind: ActionConsume}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			st, act := stepSeq(State{}, tc.focus, tc.keys...)
			if act != tc.want || st.Pending() != "" {
				t.Fatalf("got (%+v, pending=%q), want (%+v, pending=\"\")", act, st.Pending(), tc.want)
			}
		})
	}

	t.Run("outline_pending_d_and_escape", func(t *testing.T) {
		t.Parallel()

		st, act := Step(State{}, key("d"), FocusOutline)
		if act.Kind != ActionConsume || st.Pending() != "d" {
			t.Fatalf("first d: got (%+v, pending=%q), want (ActionConsume, \"d\")", act, st.Pending())
		}

		st, act = Step(st, KeyInput{Escape: true}, FocusOutline)
		if act.Kind != ActionConsume || st.Pending() != "" {
			t.Fatalf("d then Esc: got (%+v, pending=%q), want (ActionConsume, \"\")", act, st.Pending())
		}
	})

	t.Run("gui_panes_consume_unbound_printable_but_pass_special_keys", func(t *testing.T) {
		t.Parallel()

		panes := []FocusKind{FocusOutline, FocusTable, FocusGrid, FocusCanvas}
		for _, focus := range panes {
			for _, ev := range []KeyInput{key("a"), key("x"), key("z"), key(" ")} {
				st, act := Step(State{}, ev, focus)
				if act.Kind != ActionConsume || st.Pending() != "" {
					t.Errorf("focus=%v printable %+v: got (%+v, pending=%q), want ActionConsume", focus, ev, act, st.Pending())
				}
			}
			for _, ev := range []KeyInput{
				{Char: "\uF701"}, // macOS NSUp/DownArrowFunctionKey (PUA)
				{Char: "\uF705"}, // macOS NSF2FunctionKey (PUA)
				{Char: "\t"},
				{Char: "\x19", Shift: true},
				{Backspace: true},
				ctrl(";"),
			} {
				st, act := Step(State{}, ev, focus)
				if act.Kind != ActionNone || st.Pending() != "" {
					t.Errorf("focus=%v special %+v: got (%+v, pending=%q), want ActionNone", focus, ev, act, st.Pending())
				}
			}
		}
	})
}

func TestWindowAndTabChords(t *testing.T) {
	t.Parallel()

	paneTests := []struct {
		name    string
		second  KeyInput
		wantDir PaneDir
	}{
		{name: "h", second: key("h"), wantDir: DirLeft},
		{name: "j", second: key("j"), wantDir: DirDown},
		{name: "k", second: key("k"), wantDir: DirUp},
		{name: "l", second: key("l"), wantDir: DirRight},
		{name: "w", second: key("w"), wantDir: DirNext},
		{name: "p", second: key("p"), wantDir: DirPrev},
		{name: "shift_W", second: KeyInput{Char: "W", Shift: true}, wantDir: DirPrev},
		{name: "ctrl_h", second: ctrl("h"), wantDir: DirLeft},
		{name: "ctrl_j", second: ctrl("j"), wantDir: DirDown},
		{name: "ctrl_k", second: ctrl("k"), wantDir: DirUp},
		{name: "ctrl_l", second: ctrl("l"), wantDir: DirRight},
		{name: "ctrl_w", second: ctrl("w"), wantDir: DirNext},
		{name: "ctrl_p", second: ctrl("p"), wantDir: DirPrev},
		{name: "raw_ctrl_h", second: KeyInput{Char: "\x08", Ctrl: true}, wantDir: DirLeft},
	}

	for _, tc := range paneTests {
		t.Run("ctrl_w_"+tc.name, func(t *testing.T) {
			t.Parallel()

			for _, f := range []FocusKind{FocusNone, FocusEditor, FocusGrid, FocusOutline} {
				st, act1 := Step(State{}, ctrl("w"), f)
				if act1.Kind != ActionConsume || st.Pending() == "" {
					t.Fatalf("focus=%d first Ctrl+W: act=%+v pending=%q", f, act1, st.Pending())
				}
				st, act2 := Step(st, tc.second, f)
				if act2.Kind != ActionFocusPane || act2.Dir != tc.wantDir || st.Pending() != "" {
					t.Fatalf("focus=%d second %+v: act=%+v pending=%q", f, tc.second, act2, st.Pending())
				}
			}
		})
	}

	t.Run("ctrl_w_invalid_clears", func(t *testing.T) {
		t.Parallel()

		st, _ := Step(State{}, ctrl("w"), FocusGrid)
		st, act := Step(st, key("z"), FocusGrid)
		if act.Kind != ActionConsume || st.Pending() != "" {
			t.Fatalf("Ctrl+W z: act=%+v pending=%q", act, st.Pending())
		}
	})

	tabTests := []struct {
		name string
		keys []KeyInput
		want Action
	}{
		{name: "gt", keys: []KeyInput{key("g"), key("t")}, want: Action{Kind: ActionSwitchTab, TabDelta: 1, Count: 1}},
		{name: "gT", keys: []KeyInput{key("g"), {Char: "T", Shift: true}}, want: Action{Kind: ActionSwitchTab, TabDelta: -1, Count: 1}},
		{name: "3gt", keys: []KeyInput{key("3"), key("g"), key("t")}, want: Action{Kind: ActionSwitchTab, TabIndex: 3, Count: 3}},
		{name: "2gT", keys: []KeyInput{key("2"), key("g"), key("T")}, want: Action{Kind: ActionSwitchTab, TabDelta: -2, Count: 2}},
	}
	for _, tc := range tabTests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, f := range []FocusKind{FocusNone, FocusGrid, FocusOutline} {
				st, act := stepSeq(State{}, f, tc.keys...)
				if act != tc.want || st.Pending() != "" {
					t.Fatalf("focus=%d: got (%+v, pending=%q), want %+v", f, act, st.Pending(), tc.want)
				}
			}
		})
	}
}
