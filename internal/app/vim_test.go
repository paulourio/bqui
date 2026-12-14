package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVimSettings(t *testing.T) {
	// Default: both switches off, home-row hint alphabet, Space leader, no warnings.
	cfg, warnings := VimSettings(nil)
	wantDefault := VimConfig{Editor: false, Navigation: false, HintChars: DefaultHintChars, Leader: DefaultVimLeader}
	if cfg != wantDefault || len(warnings) != 0 {
		t.Fatalf("VimSettings(nil) = %+v, warnings %q; want %+v", cfg, warnings, wantDefault)
	}

	// JSON wire shape matches what bqui-vim.js reads from setOptions.bquiVim.
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if string(raw) != `{"editor":false,"navigation":false,"hintChars":"asdfghjkl","leader":" "}` {
		t.Errorf("json.Marshal(VimConfig) = %s", raw)
	}

	// Independent toggles, case-folded hint_chars, and custom leader.
	cfg, warnings = VimSettings(map[string]any{
		"vim": map[string]any{
			"editor":     true,
			"navigation": false,
			"hint_chars": "AOEUIDHTNS",
			"leader":     ",",
		},
	})
	if cfg != (VimConfig{Editor: true, Navigation: false, HintChars: "aoeuidhtns", Leader: ","}) || len(warnings) != 0 {
		t.Errorf("editor-only = %+v, warnings %q", cfg, warnings)
	}

	// "space" normalizes to " ".
	cfg, warnings = VimSettings(map[string]any{
		"vim": map[string]any{
			"navigation": true,
			"leader":     "SPACE",
		},
	})
	if cfg != (VimConfig{Editor: false, Navigation: true, HintChars: DefaultHintChars, Leader: " "}) || len(warnings) != 0 {
		t.Errorf("navigation-only = %+v, warnings %q", cfg, warnings)
	}

	// Invalid values keep defaults and emit warnings naming [ui.vim].
	cfg, warnings = VimSettings(map[string]any{
		"vim": map[string]any{
			"editor":     "yes",
			"navigation": int64(1),
			"hint_chars": "abc",
			"leader":     "5",
			"unknown":    true,
		},
	})
	if cfg != wantDefault || len(warnings) != 5 {
		t.Fatalf("invalid = %+v, warnings %q; want defaults and 5 warnings", cfg, warnings)
	}

	for _, w := range warnings {
		if !strings.HasPrefix(w, "[ui.vim] ") {
			t.Errorf("warning %q does not name [ui.vim]", w)
		}
	}
}

func TestVimHintsWindowRoles(t *testing.T) {
	if got := ResultsWindowRole("bqui.vimHints"); got != RoleResults {
		t.Errorf("ResultsWindowRole(bqui.vimHints) = %d, want RoleResults (%d)", got, RoleResults)
	}

	if got := InspectorWindowRole("bqui.vimHints"); got != RoleInspector {
		t.Errorf("InspectorWindowRole(bqui.vimHints) = %d, want RoleInspector (%d)", got, RoleInspector)
	}
}
