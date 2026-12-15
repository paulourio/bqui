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
		{ModeVisualLine, "V-LINE"},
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

	if st := zero.EnterHints(nil); st.Mode() != ModeNormal {
		t.Fatalf("EnterHints(nil) mode = %v, want ModeNormal", st.Mode())
	}

	labels := []string{"a", "s", "d"}
	st := zero.EnterHints(labels)
	labels[0] = "z"
	next, act := Step(st, key("a"), FocusGrid)
	if act.Kind != ActionActivateHint || act.HintIndex != 0 || next.Mode() != ModeNormal {
		t.Fatalf("mutated caller slice affected State: next=%v act=%+v", next.Mode(), act)
	}
	if st.Mode() != ModeHints || st.HintTyped() != "" {
		t.Fatalf("Step mutated original State value: mode=%v typed=%q", st.Mode(), st.HintTyped())
	}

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
			{mode: ModeVisualLine},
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
			key("g"), key("v"), key("y"), key("o"), key("i"), key(" "),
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
			key("1"), key("0"), key("$"), key(" "),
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

		st, act := Step(st, ctrl("w"), FocusEditor)
		if act.Kind != ActionConsume || st.Pending() == "" {
			t.Fatalf("FocusEditor Ctrl+W: got act=%v pending=%q", act.Kind, st.Pending())
		}
		st, act = Step(st, key("j"), FocusEditor)
		if act.Kind != ActionFocusPane || act.Dir != DirDown || st.Pending() != "" {
			t.Fatalf("FocusEditor Ctrl+W j: got act=%+v pending=%q", act, st.Pending())
		}
	})

	t.Run("focus_vim_editor_passes_all_keys_except_hints", func(t *testing.T) {
		t.Parallel()

		keys := []KeyInput{
			key("j"), key("k"), key("h"), key("l"), key("f"),
			key("/"), key("g"), key("G"), key("v"), key("y"),
			key("1"), key("0"), key("$"), key(" "),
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

		hints := (State{}).EnterHints([]string{"a", "s"})
		afterHit, actHit := Step(hints, key("s"), FocusVimEditor)
		if actHit.Kind != ActionActivateHint || actHit.HintIndex != 1 || afterHit.Mode() != ModeNormal {
			t.Fatalf("FocusVimEditor ModeHints 's': got (%v, %+v)", afterHit.Mode(), actHit)
		}
	})

	t.Run("ctrl_bracket_acts_as_escape", func(t *testing.T) {
		t.Parallel()

		ctrlEsc := KeyInput{Escape: true, Ctrl: true}

		for _, k := range []string{"v", "V"} {
			vis, _ := Step(State{}, key(k), FocusGrid)
			st, act := Step(vis, ctrlEsc, FocusGrid)
			if st.Mode() != ModeNormal || act != (Action{Kind: ActionToggleVisual, Extend: false}) {
				t.Fatalf("visual %s Ctrl+[: got (%v, %+v)", k, st.Mode(), act)
			}
		}

		pending, _ := stepSeq(State{}, FocusGrid, key("5"), key("g"))
		st, act := Step(pending, ctrlEsc, FocusGrid)
		if act.Kind != ActionConsume || st.Pending() != "" {
			t.Fatalf("pending 5g Ctrl+[: got (%q, %+v)", st.Pending(), act)
		}

		st, act = Step(State{}, ctrlEsc, FocusGrid)
		if act.Kind != ActionFocusEditor || st.Mode() != ModeNormal {
			t.Fatalf("clean normal Ctrl+[: got (%v, %+v)", st.Mode(), act)
		}
	})

	t.Run("focus_none_rejects_pane_motions", func(t *testing.T) {
		t.Parallel()

		ignored := []KeyInput{
			key("j"), key("k"), key("h"), key("l"), key("w"), key("b"),
			key("0"), key("$"), key("G"), key("v"), key("V"), key("y"), key("Y"),
			key("o"), key("i"), key("+"), key("-"), key("m"), key("c"), key("q"),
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

		for _, focus := range []FocusKind{FocusGrid, FocusTable, FocusOutline, FocusCanvas, FocusNone} {
			for _, ev := range []KeyInput{key("e"), {Escape: true}} {
				st, act := Step(State{}, ev, focus)
				if act.Kind != ActionFocusEditor || st.Mode() != ModeNormal {
					t.Errorf("focus=%v ev=%+v: got (%v, %+v), want ActionFocusEditor", focus, ev, st.Mode(), act)
				}
			}
		}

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
	})
}

func TestModeHintsFlow(t *testing.T) {
	t.Parallel()

	dvorakLabels := AssignHints(15, "aoeuidhtns")
	start := (State{}).EnterHints(dvorakLabels)

	st, act := Step(start, key("o"), FocusGrid)
	if act.Kind != ActionActivateHint || act.HintIndex != 0 || act.HintTyped != "o" || st.Mode() != ModeNormal {
		t.Fatalf("got act=%+v mode=%v, want ActionActivateHint idx=0", act, st.Mode())
	}

	st, act = Step(start, key("A"), FocusTextInput)
	if act.Kind != ActionUpdateHints || act.HintTyped != "a" || st.Mode() != ModeHints {
		t.Fatalf("after 'A': st=(%v,%q) act=%+v", st.Mode(), st.HintTyped(), act)
	}
	st, act = Step(st, KeyInput{Backspace: true}, FocusTextInput)
	if act.Kind != ActionUpdateHints || act.HintTyped != "" {
		t.Fatalf("after Backspace: act=%+v", act)
	}
	st, act = stepSeq(st, FocusEditor, key("a"), key("E"))
	if act.Kind != ActionActivateHint || act.HintIndex != 11 || st.Mode() != ModeNormal {
		t.Fatalf("after 'aE': st=%v act=%+v", st.Mode(), act)
	}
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
		{name: "at_max", digits: "10000", motion: key("j"), wantKind: ActionMove, wantDRow: MaxCount, wantCount: MaxCount},
		{name: "above_max_clamped", digits: "99999999", motion: key("k"), wantKind: ActionMove, wantDRow: -MaxCount, wantCount: MaxCount},
		{name: "count_ctrl_d", digits: "3", motion: ctrl("d"), wantKind: ActionPage, wantDRow: 3, wantCount: 3},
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
			if act.Kind != tc.wantKind || act.DRow != tc.wantDRow || act.Count != tc.wantCount || st.Pending() != "" {
				t.Fatalf("got act=%+v pending=%q, want kind=%v DRow=%d Count=%d", act, st.Pending(), tc.wantKind, tc.wantDRow, tc.wantCount)
			}
		})
	}
}

func TestGridVisualAndDomainActions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		focus FocusKind
		keys  []KeyInput
		want  Action
	}{
		{name: "grid_j", focus: FocusGrid, keys: []KeyInput{key("j")}, want: Action{Kind: ActionMove, DRow: 1, Count: 1}},
		{name: "grid_3w", focus: FocusGrid, keys: []KeyInput{key("3"), key("w")}, want: Action{Kind: ActionMove, DCol: 3, Count: 3}},
		{name: "grid_0", focus: FocusGrid, keys: []KeyInput{key("0")}, want: Action{Kind: ActionEdge, Horizontal: true, End: false}},
		{name: "grid_dollar", focus: FocusGrid, keys: []KeyInput{key("$")}, want: Action{Kind: ActionEdge, Horizontal: true, End: true}},
		{name: "grid_gg", focus: FocusGrid, keys: []KeyInput{key("g"), key("g")}, want: Action{Kind: ActionEdge, Horizontal: false, End: false}},
		{name: "grid_gd", focus: FocusGrid, keys: []KeyInput{key("g"), key("d")}, want: Action{Kind: ActionGoToSource}},
		{name: "grid_yy", focus: FocusGrid, keys: []KeyInput{key("y"), key("y")}, want: Action{Kind: ActionCopy, CopyKind: CopyPrimary, WholeRow: true, Count: 1}},
		{name: "grid_yj", focus: FocusGrid, keys: []KeyInput{key("y"), key("j")}, want: Action{Kind: ActionCopy, CopyKind: CopyJSON, WholeRow: false, Count: 1}},
		{name: "grid_Y", focus: FocusGrid, keys: []KeyInput{key("Y")}, want: Action{Kind: ActionCopy, CopyKind: CopySecondary, WholeRow: false, Count: 1}},
		{name: "grid_m_menu", focus: FocusGrid, keys: []KeyInput{key("m")}, want: Action{Kind: ActionContextMenu}},
		{name: "grid_c_colmenu", focus: FocusGrid, keys: []KeyInput{key("c")}, want: Action{Kind: ActionColumnMenu}},
		{name: "grid_t_picker", focus: FocusGrid, keys: []KeyInput{key("t")}, want: Action{Kind: ActionTablePicker}},
		{name: "grid_q_query", focus: FocusGrid, keys: []KeyInput{key("q")}, want: Action{Kind: ActionQuery, NewQuery: false}},
		{name: "grid_Q_new_query", focus: FocusGrid, keys: []KeyInput{key("Q")}, want: Action{Kind: ActionQuery, NewQuery: true}},
		{name: "grid_eq_autofit", focus: FocusGrid, keys: []KeyInput{key("=")}, want: Action{Kind: ActionFormatOrFit}},
		{name: "grid_R_refresh", focus: FocusGrid, keys: []KeyInput{key("R")}, want: Action{Kind: ActionRefresh}},
		{name: "grid_W_window", focus: FocusGrid, keys: []KeyInput{key("W")}, want: Action{Kind: ActionOpenWindow}},
		{name: "grid_whichkey", focus: FocusGrid, keys: []KeyInput{key("?")}, want: Action{Kind: ActionShowWhichKey}},
		{name: "table_v_consumed", focus: FocusTable, keys: []KeyInput{key("v")}, want: Action{Kind: ActionConsume}},
		{name: "table_V_consumed", focus: FocusTable, keys: []KeyInput{key("V")}, want: Action{Kind: ActionConsume}},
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

	t.Run("visual_grid_and_visual_line_lifecycle", func(t *testing.T) {
		t.Parallel()

		st, act := Step(State{}, key("v"), FocusGrid)
		if st.Mode() != ModeVisualGrid || act != (Action{Kind: ActionToggleVisual, Extend: true, Linewise: false}) {
			t.Fatalf("enter visual: mode=%v act=%+v", st.Mode(), act)
		}

		// Switching from v to V transitions directly to ModeVisualLine.
		st, act = Step(st, key("V"), FocusGrid)
		if st.Mode() != ModeVisualLine || act != (Action{Kind: ActionToggleVisual, Extend: true, Linewise: true}) {
			t.Fatalf("switch v->V: mode=%v act=%+v", st.Mode(), act)
		}

		// j/k in ModeVisualLine sets Extend=true, Linewise=true; h/l is consumed cleanly.
		st, act = Step(st, key("j"), FocusGrid)
		if st.Mode() != ModeVisualLine || act != (Action{Kind: ActionMove, DRow: 1, Count: 1, Extend: true, Linewise: true}) {
			t.Fatalf("V-LINE j: mode=%v act=%+v", st.Mode(), act)
		}
		st, act = Step(st, key("l"), FocusGrid)
		if st.Mode() != ModeVisualLine || act.Kind != ActionConsume {
			t.Fatalf("V-LINE l: mode=%v act=%+v", st.Mode(), act)
		}

		// Enter or q in ModeVisualLine executes ActionOpen / ActionQuery and exits to ModeNormal.
		afterQ, actQ := Step(st, key("q"), FocusGrid)
		if afterQ.Mode() != ModeNormal || actQ != (Action{Kind: ActionQuery, NewQuery: false}) {
			t.Fatalf("V-LINE q: mode=%v act=%+v", afterQ.Mode(), actQ)
		}

		// y in ModeVisualLine copies WholeRow=true and exits to ModeNormal.
		afterY, actY := Step(st, key("y"), FocusGrid)
		if afterY.Mode() != ModeNormal || actY != (Action{Kind: ActionCopy, CopyKind: CopyPrimary, WholeRow: true, Count: 1}) {
			t.Fatalf("V-LINE y: mode=%v act=%+v", afterY.Mode(), actY)
		}

		// V toggles off ModeVisualLine.
		afterV, actV := Step(st, key("V"), FocusGrid)
		if afterV.Mode() != ModeNormal || actV != (Action{Kind: ActionToggleVisual, Extend: false}) {
			t.Fatalf("V-LINE V off: mode=%v act=%+v", afterV.Mode(), actV)
		}
	})
}

func TestOutlineCanvasAndLeaderActions(t *testing.T) {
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
		{name: "outline_preview", focus: FocusOutline, keys: []KeyInput{key("p")}, want: Action{Kind: ActionPreview}},
		{name: "outline_new_query", focus: FocusOutline, keys: []KeyInput{{Char: "%", Shift: true}}, want: Action{Kind: ActionNewQuery}},
		{name: "outline_new_folder", focus: FocusOutline, keys: []KeyInput{{Char: "A", Shift: true}}, want: Action{Kind: ActionNewFolder}},
		{name: "outline_rename", focus: FocusOutline, keys: []KeyInput{key("r")}, want: Action{Kind: ActionRename}},
		{name: "outline_delete_dd", focus: FocusOutline, keys: []KeyInput{key("d"), key("d")}, want: Action{Kind: ActionDelete}},
		{name: "outline_format_eq", focus: FocusOutline, keys: []KeyInput{key("=")}, want: Action{Kind: ActionFormatOrFit}},
		{name: "outline_back_minus", focus: FocusOutline, keys: []KeyInput{key("-")}, want: Action{Kind: ActionBack}},
		{name: "outline_section_next", focus: FocusOutline, keys: []KeyInput{key("}")}, want: Action{Kind: ActionSectionJump, DRow: 1, Count: 1}},
		{name: "outline_section_prev", focus: FocusOutline, keys: []KeyInput{key("{")}, want: Action{Kind: ActionSectionJump, DRow: -1, Count: 1}},
		{name: "canvas_zoom_in_plus", focus: FocusCanvas, keys: []KeyInput{key("+")}, want: Action{Kind: ActionZoom, ZoomDelta: 1, Count: 1}},
		{name: "canvas_zoom_in_eq", focus: FocusCanvas, keys: []KeyInput{key("=")}, want: Action{Kind: ActionZoom, ZoomDelta: 1, Count: 1}},
		{name: "canvas_zoom_out", focus: FocusCanvas, keys: []KeyInput{key("-")}, want: Action{Kind: ActionZoom, ZoomDelta: -1, Count: 1}},
		{name: "canvas_zoom_reset", focus: FocusCanvas, keys: []KeyInput{key("0")}, want: Action{Kind: ActionZoom, ZoomDelta: 0}},
		{name: "leader_sk", focus: FocusOutline, keys: []KeyInput{key(" "), key("s"), key("k")}, want: Action{Kind: ActionLeader, Leader: LeaderSearchKeymaps}},
		{name: "leader_sf", focus: FocusGrid, keys: []KeyInput{key(" "), key("s"), key("f")}, want: Action{Kind: ActionLeader, Leader: LeaderSearchFiles}},
		{name: "leader_sg", focus: FocusGrid, keys: []KeyInput{key(" "), key("s"), key("g")}, want: Action{Kind: ActionLeader, Leader: LeaderSearchGrep}},
		{name: "leader_sw", focus: FocusGrid, keys: []KeyInput{key(" "), key("s"), key("w")}, want: Action{Kind: ActionLeader, Leader: LeaderSearchWord}},
		{name: "leader_sr", focus: FocusNone, keys: []KeyInput{key(" "), key("s"), key("r")}, want: Action{Kind: ActionLeader, Leader: LeaderSearchResume}},
		{name: "leader_cf", focus: FocusOutline, keys: []KeyInput{key(" "), key("c"), key("f")}, want: Action{Kind: ActionLeader, Leader: LeaderFormat}},
		{name: "leader_pv", focus: FocusGrid, keys: []KeyInput{key(" "), key("p"), key("v")}, want: Action{Kind: ActionLeader, Leader: LeaderFocusQueries}},
		{name: "leader_pe", focus: FocusGrid, keys: []KeyInput{key(" "), key("p"), key("e")}, want: Action{Kind: ActionLeader, Leader: LeaderFocusExplorer}},
		{name: "leader_lt", focus: FocusOutline, keys: []KeyInput{key(" "), key("l"), key("t")}, want: Action{Kind: ActionLeader, Leader: LeaderDiagnostics}},
		{name: "leader_space", focus: FocusOutline, keys: []KeyInput{key(" "), key(" ")}, want: Action{Kind: ActionLeader, Leader: LeaderSearchAll}},
		{name: "leader_question", focus: FocusOutline, keys: []KeyInput{key(" "), key("?")}, want: Action{Kind: ActionShowWhichKey}},
		{name: "leader_f_hints", focus: FocusOutline, keys: []KeyInput{key(" "), key("f")}, want: Action{Kind: ActionEnterHints}},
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

	t.Run("custom_comma_leader_and_pending_display", func(t *testing.T) {
		t.Parallel()

		st, act := StepWithLeader(State{}, key(","), FocusOutline, ",")
		if act.Kind != ActionConsume || st.Prefix() != PrefixLeader || st.Pending() != "," {
			t.Fatalf("comma leader step 1: act=%+v prefix=%q pending=%q", act, st.Prefix(), st.Pending())
		}
		st, act = StepWithLeader(st, key("s"), FocusOutline, ",")
		if act.Kind != ActionConsume || st.Prefix() != PrefixLeaderS || st.Pending() != ",s" {
			t.Fatalf("comma leader step 2: act=%+v prefix=%q pending=%q", act, st.Prefix(), st.Pending())
		}
		st, act = StepWithLeader(st, key("k"), FocusOutline, ",")
		if act != (Action{Kind: ActionLeader, Leader: LeaderSearchKeymaps}) || st.Pending() != "" {
			t.Fatalf("comma leader step 3: act=%+v pending=%q", act, st.Pending())
		}
	})

	t.Run("gui_panes_consume_unbound_printable_but_pass_special_keys", func(t *testing.T) {
		t.Parallel()

		panes := []FocusKind{FocusOutline, FocusTable, FocusGrid, FocusCanvas}
		for _, focus := range panes {
			for _, ev := range []KeyInput{key("a"), key("x"), key("z")} {
				st, act := Step(State{}, ev, focus)
				if act.Kind != ActionConsume || st.Pending() != "" {
					t.Errorf("focus=%v printable %+v: got (%+v, pending=%q), want ActionConsume", focus, ev, act, st.Pending())
				}
			}
			for _, ev := range []KeyInput{
				{Char: "\uF701"},
				{Char: "\uF705"},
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

	st, act1 := Step(State{}, ctrl("w"), FocusGrid)
	if act1.Kind != ActionConsume || st.Pending() != "⌃W" {
		t.Fatalf("Ctrl+W: act=%+v pending=%q", act1, st.Pending())
	}
	st, act2 := Step(st, key("l"), FocusGrid)
	if act2.Kind != ActionFocusPane || act2.Dir != DirRight || st.Pending() != "" {
		t.Fatalf("Ctrl+W l: act=%+v pending=%q", act2, st.Pending())
	}

	st, act := stepSeq(State{}, FocusOutline, key("3"), key("g"), key("t"))
	if act != (Action{Kind: ActionSwitchTab, TabIndex: 3, Count: 3}) || st.Pending() != "" {
		t.Fatalf("3gt: got (%+v, %q)", act, st.Pending())
	}
}
