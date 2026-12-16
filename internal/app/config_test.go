package app

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/settings"
)

func loadConfig(t *testing.T, user, folder string) *bqconfig.LoadedConfig {
	t.Helper()

	root := t.TempDir()
	userPath := filepath.Join(root, "user.toml")

	if user != "" {
		if err := os.WriteFile(userPath, []byte(user), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	wb := filepath.Join(root, "home", "lib", "q4")
	if err := os.MkdirAll(wb, 0o750); err != nil {
		t.Fatal(err)
	}

	if folder != "" {
		cfgPath := bqconfig.FolderConfigPath(filepath.Join(root, "home", "lib"))
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(cfgPath, []byte(folder), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	l, err := bqconfig.NewLoader("", bqconfig.WithHome(filepath.Join(root, "home")), bqconfig.WithUserConfig(userPath))
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := l.ConfigFor(filepath.Join(wb, "revenue.sql"), false)
	if err != nil {
		t.Fatal(err)
	}

	return cfg
}

func TestApplyConfigLabelsAndLimit(t *testing.T) {
	cfg := loadConfig(t,
		"[labels]\nowner = \"pat\"\n[billing_labels.acme-prod]\ncost_center = \"cc-1\"\n[cost]\nmax_bytes_billed = \"10 GB\"\n",
		"[labels]\nanalysis = \"{folder}\"\n[cost]\nmax_bytes_billed = \"50 GB\"\n")

	req := bq.QueryRequest{Project: "acme-prod", MaxBytesBilled: 20e9}
	if err := ApplyConfig(cfg, &req, ConfigScope{Workbook: "Q4 Revenue"}); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"owner": "pat", "cost_center": "cc-1", "analysis": "q4",
		LabelRunBy: RunByBqui, LabelWorkbook: "q4_revenue",
	}
	if !reflect.DeepEqual(req.Labels, want) {
		t.Fatalf("labels = %v, want %v", req.Labels, want)
	}

	if req.MaxBytesBilled != 10e9 {
		t.Fatalf("limit = %d, want the strictest, 10 GB", req.MaxBytesBilled)
	}

	dev := bq.QueryRequest{Project: "acme-dev"}
	if err := ApplyConfig(cfg, &dev, ConfigScope{}); err != nil {
		t.Fatal(err)
	}

	if _, ok := dev.Labels["cost_center"]; ok || dev.MaxBytesBilled != 10e9 {
		t.Fatalf("acme-dev request = %+v", dev)
	}
}

func TestMonacoOptionsCoverSchema(t *testing.T) {
	keys := map[string]bool{}

	for _, s := range settings.UI() {
		if key, ok := strings.CutPrefix(s.Path, "ui.editor."); ok {
			keys[key] = true

			if monacoOptions[key] == "" {
				t.Errorf("[ui.editor] %s has no Monaco option", key)
			}
		}
	}

	for key := range monacoOptions {
		if !keys[key] {
			t.Errorf("Monaco option for %s, which the schema does not list", key)
		}
	}
}

func TestEditorOptions(t *testing.T) {
	opts, warnings := EditorOptions(map[string]any{"editor": map[string]any{
		"minimap": false, "rulers": []any{int64(80), int64(120)}, "tab_size": int64(4),
		"word_wrap": "sideways", "fonts": "x",
	}})

	if got := opts["minimap"]; !reflect.DeepEqual(got, map[string]any{"enabled": false}) {
		t.Fatalf("minimap = %v", got)
	}

	if !reflect.DeepEqual(opts["rulers"], []int{80, 120}) || opts["tabSize"] != 4 {
		t.Fatalf("rulers/tabSize = %v / %v", opts["rulers"], opts["tabSize"])
	}

	if opts["wordWrap"] != "off" {
		t.Fatalf("an invalid word_wrap keeps the default, got %v", opts["wordWrap"])
	}

	if len(warnings) != 2 {
		t.Fatalf("warnings = %q, want one invalid value and one unknown key", warnings)
	}

	defaults, none := EditorOptions(nil)
	if len(none) != 0 || defaults["tabSize"] != 2 {
		t.Fatalf("defaults = %v, warnings %v", defaults, none)
	}

	// Without the autocomplete keys the page gets Monaco's defaults back.
	if defaults["quickSuggestionsDelay"] != 10 || !reflect.DeepEqual(defaults["quickSuggestions"], quickSuggestionsDefault) {
		t.Errorf("autocomplete defaults = %v, %v", defaults["quickSuggestionsDelay"], defaults["quickSuggestions"])
	}

	// Alignment while typing is on unless the file turns it off.
	off, _ := EditorOptions(map[string]any{"editor": map[string]any{"align_on_type": false}})
	if defaults["bquiAlignOnType"] != true || off["bquiAlignOnType"] != false {
		t.Errorf("bquiAlignOnType: default %v, off %v", defaults["bquiAlignOnType"], off["bquiAlignOnType"])
	}

	// Cursor blinking defaults to "blink", forwards valid values, and falls back on invalid values.
	solid, sw := EditorOptions(map[string]any{"editor": map[string]any{"cursor_blinking": "solid"}})
	badBlink, bw := EditorOptions(map[string]any{"editor": map[string]any{"cursor_blinking": "pulse"}})
	if defaults["cursorBlinking"] != "blink" || solid["cursorBlinking"] != "solid" || len(sw) != 0 ||
		badBlink["cursorBlinking"] != "blink" || len(bw) != 1 {
		t.Errorf("cursorBlinking: default=%v solid=%v(%q) bad=%v(%q)",
			defaults["cursorBlinking"], solid["cursorBlinking"], sw, badBlink["cursorBlinking"], bw)
	}
}

// The editor gets the family's bare name ("" when unset, so removing the
// line goes back to Fira Code); FontFamilies reads both keys, and an
// invalid value reads as the default.
func TestFontFamilies(t *testing.T) {
	ui := map[string]any{
		"editor":  map[string]any{"font_family": "JetBrains Mono"},
		"results": map[string]any{"font_family": "Menlo"},
	}

	if opts, warnings := EditorOptions(ui); opts["fontFamily"] != "JetBrains Mono" || len(warnings) != 0 {
		t.Errorf("fontFamily = %v, warnings %q", opts["fontFamily"], warnings)
	}

	if defaults, _ := EditorOptions(nil); defaults["fontFamily"] != "" {
		t.Errorf("unset fontFamily = %v, want \"\"", defaults["fontFamily"])
	}

	if editor, results := FontFamilies(ui); editor != "JetBrains Mono" || results != "Menlo" {
		t.Errorf("FontFamilies = %q, %q", editor, results)
	}

	bad := map[string]any{"results": map[string]any{"font_family": int64(3)}}
	if editor, results := FontFamilies(bad); editor != "" || results != "" {
		t.Errorf("invalid: FontFamilies = %q, %q; want the defaults", editor, results)
	}
}

func TestEditorOptionsAutocomplete(t *testing.T) {
	opts, warnings := EditorOptions(map[string]any{"editor": map[string]any{
		"suggest_as_you_type": false, "suggest_delay": int64(300),
	}})
	if len(warnings) != 0 || opts["quickSuggestions"] != false || opts["quickSuggestionsDelay"] != 300 {
		t.Errorf("opts %v / %v, warnings %q", opts["quickSuggestions"], opts["quickSuggestionsDelay"], warnings)
	}

	// The delay's bounds: 0 and 2000 pass, 2001 keeps the default.
	for v, want := range map[int64]any{0: 0, 2000: 2000, 2001: 10, -1: 10} {
		opts, _ = EditorOptions(map[string]any{"editor": map[string]any{"suggest_delay": v}})
		if opts["quickSuggestionsDelay"] != want {
			t.Errorf("suggest_delay %d = %v, want %v", v, opts["quickSuggestionsDelay"], want)
		}
	}

	if opts, w := EditorOptions(map[string]any{"editor": map[string]any{"suggest_as_you_type": "yes"}}); len(w) != 1 ||
		!reflect.DeepEqual(opts["quickSuggestions"], quickSuggestionsDefault) {
		t.Errorf("invalid suggest_as_you_type: %v, %q", opts["quickSuggestions"], w)
	}
}

func TestEditorOptionsHover(t *testing.T) {
	defaults, warnings := EditorOptions(nil)
	if len(warnings) != 0 || !reflect.DeepEqual(defaults["hover"], map[string]any{"enabled": "on"}) {
		t.Fatalf("default hover = %v, warnings %q", defaults["hover"], warnings)
	}

	off, warnings := EditorOptions(map[string]any{"editor": map[string]any{"hover": false}})
	if len(warnings) != 0 || !reflect.DeepEqual(off["hover"], map[string]any{"enabled": "off"}) {
		t.Fatalf("hover=false → %v, warnings %q", off["hover"], warnings)
	}

	on, warnings := EditorOptions(map[string]any{"editor": map[string]any{"hover": true}})
	if len(warnings) != 0 || !reflect.DeepEqual(on["hover"], map[string]any{"enabled": "on"}) {
		t.Fatalf("hover=true → %v, warnings %q", on["hover"], warnings)
	}

	bad, warnings := EditorOptions(map[string]any{"editor": map[string]any{"hover": "off"}})
	if len(warnings) != 1 || !reflect.DeepEqual(bad["hover"], map[string]any{"enabled": "on"}) {
		t.Errorf("invalid hover → %v, warnings %q", bad["hover"], warnings)
	}
}

func TestInlineCompletionOptions(t *testing.T) {
	for _, tc := range []struct {
		delay string
		ms    int64
		warn  bool
	}{
		{"0ms", 0, false}, {"2s", 2000, false}, {"2.1s", 150, true}, {"bad", 150, true},
	} {
		opts, w := EditorOptions(map[string]any{"completion": map[string]any{"bqpls_delay": tc.delay}})
		c, ok := opts["bquiCompletion"].(map[string]any)
		if !ok || c["bqpls_delay"] != tc.ms || c["bqpls"] != "automatic" || c["ai"] != "on_request" || c["ai_delay"] != int64(300) ||
			c["ai_source"] != "compose" || c["agent_delay"] != int64(1000) || (len(w) > 0) != tc.warn {
			t.Fatalf("delay %q: %+v, warnings %v", tc.delay, c, w)
		}
	}
}

// [ui.completion] match reaches the page in the user's order; an invalid
// list keeps the default and warns.
func TestCompletionMatchOption(t *testing.T) {
	def := []string{"prefix", "substring", "fuzzy"}

	for _, tc := range []struct {
		in   any
		want []string
		warn bool
	}{
		{nil, def, false},
		{[]any{"fuzzy", "prefix"}, []string{"fuzzy", "prefix"}, false},
		{[]any{"substring"}, []string{"substring"}, false},
		{[]any{}, def, true},
		{[]any{"prefix", "prefix"}, def, true},
		{[]any{"prefix", "glob"}, def, true},
		{"prefix", def, true},
	} {
		ui := map[string]any{"completion": map[string]any{}}
		if tc.in != nil {
			ui["completion"].(map[string]any)["match"] = tc.in
		}

		opts, w := EditorOptions(ui)
		c, _ := opts["bquiCompletion"].(map[string]any)

		if got, _ := c["match"].([]string); !slices.Equal(got, tc.want) || (len(w) > 0) != tc.warn {
			t.Errorf("match %v: got %v, warnings %v; want %v (warn %v)", tc.in, c["match"], w, tc.want, tc.warn)
		}
	}
}

// TestApplyConfigDirectives checks that -- bqlang: directives set a run's
// byte limit and labels: the document's file-wide ones for any run from it,
// a statement's own only for that statement.
func TestApplyConfigDirectives(t *testing.T) {
	cfg := loadConfig(t, "[cost]\nmax_bytes_billed = \"10 GB\"\n", "")

	const (
		header = "-- bqlang: cost.max_bytes_billed = \"100 MB\"\n\nSELECT 1;\n\nSELECT 2;\n"
		scoped = "SELECT 1;\n-- bqlang: cost.max_bytes_billed = \"200 MB\", labels.team = \"x\"\nSELECT 2;\n"
		raise  = "-- bqlang: cost.max_bytes_billed = \"50 GB\"\nSELECT 1;\n"
	)

	cases := []struct {
		name  string
		sql   string
		scope ConfigScope
		limit int64
		team  string
	}{
		{"header, whole document", header, ConfigScope{}, 100e6, ""},
		{"header, statement 2", "SELECT 2;", ConfigScope{Doc: header, Origin: RunOrigin{Line: 4}}, 100e6, ""},
		{"statement directive, its statement", "SELECT 2;", ConfigScope{Doc: scoped, Origin: RunOrigin{Line: 2}}, 200e6, "x"},
		{"statement directive, statement 1", "SELECT 1;", ConfigScope{Doc: scoped}, 10e9, ""},
		{"statement directive, whole script", strings.TrimSpace(scoped), ConfigScope{}, 10e9, ""},
		{"server job, file-wide directive", "", ConfigScope{Doc: header}, 100e6, ""},
		{"server job, statement directive", "", ConfigScope{Doc: scoped}, 10e9, ""},
		{"directive raises the configured cap", raise, ConfigScope{}, 50e9, ""},
		{"statement directive, run from its comment", strings.TrimSpace(strings.TrimPrefix(scoped, "SELECT 1;\n")), ConfigScope{Doc: scoped, Origin: RunOrigin{Line: 1}}, 200e6, "x"},
		{"stale origin keeps file-wide", "SELECT 2;", ConfigScope{Doc: header, Origin: RunOrigin{Line: 3}}, 100e6, ""},
		{"SQL not from the document keeps file-wide", "CALL BQ.ABORT_SESSION();", ConfigScope{Doc: header}, 100e6, ""},
		{"no directive", "SELECT 1;", ConfigScope{}, 10e9, ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := bq.QueryRequest{Project: "acme-prod", SQL: c.sql}
			if err := ApplyConfig(cfg, &req, c.scope); err != nil {
				t.Fatal(err)
			}

			if req.MaxBytesBilled != c.limit || req.Labels["team"] != c.team {
				t.Fatalf("limit %d, team %q; want %d, %q", req.MaxBytesBilled, req.Labels["team"], c.limit, c.team)
			}
		})
	}
}

// A cost.max_bytes_billed directive overrides the configured byte limit
// as bqlang resolves it (docs/config.md §9): a size replaces the cap,
// higher or lower; "0", 0, "" and "0 B" mean no cap; a value bqlang
// cannot read leaves the configured cap.
func TestDirectiveOverridesByteLimit(t *testing.T) {
	capped := loadConfig(t, "[cost]\nmax_bytes_billed = \"10 GB\"\n", "")
	uncapped := loadConfig(t, "", "")

	doc := func(v string) string {
		return "-- bqlang: cost.max_bytes_billed = " + v + "\n\nSELECT 1;\n\nSELECT 2;\n"
	}

	cases := []struct {
		name  string
		cfg   *bqconfig.LoadedConfig
		value string
		want  int64
	}{
		{"zero string", capped, `"0"`, 0},
		{"bare zero", capped, `0`, 0},
		{"empty string", capped, `""`, 0},
		{"zero bytes", capped, `"0 B"`, 0},
		{"unreadable", capped, `"abc"`, 10e9},
		{"negative", capped, `"-5"`, 10e9},
		{"unknown unit", capped, `"1 PB"`, 10e9},
		{"larger", capped, `"50 GB"`, 50e9},
		{"smaller", capped, `"1 MB"`, 1e6},
		{"no cap configured", uncapped, `"1 MB"`, 1e6},
		{"no cap configured, zero", uncapped, `"0"`, 0},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := bq.QueryRequest{Project: "acme-prod", SQL: "SELECT 2;"}

			if err := ApplyConfig(c.cfg, &req, ConfigScope{Doc: doc(c.value), Origin: RunOrigin{Line: 4}}); err != nil {
				t.Fatal(err)
			}

			if req.MaxBytesBilled != c.want {
				t.Fatalf("limit %d, want %d", req.MaxBytesBilled, c.want)
			}
		})
	}
}

func TestEditorOptionsVim(t *testing.T) {
	defaults, warnings := EditorOptions(nil)
	if len(warnings) != 0 || defaults["bquiVim"] != (VimConfig{HintChars: DefaultHintChars, Leader: DefaultVimLeader}) {
		t.Fatalf("default bquiVim = %#v, warnings %q", defaults["bquiVim"], warnings)
	}

	opts, warnings := EditorOptions(map[string]any{
		"vim": map[string]any{
			"editor":     true,
			"navigation": true,
			"hint_chars": "AOEUIDHTNS",
			"leader":     ",",
		},
	})
	want := VimConfig{Editor: true, Navigation: true, HintChars: "aoeuidhtns", Leader: ","}
	if len(warnings) != 0 || opts["bquiVim"] != want {
		t.Fatalf("bquiVim = %#v, warnings %q; want %#v", opts["bquiVim"], warnings, want)
	}

	bad, warnings := EditorOptions(map[string]any{
		"vim": map[string]any{
			"hint_chars": "1234",
			"leader":     "ab",
			"extra":      true,
		},
	})
	if bad["bquiVim"] != (VimConfig{HintChars: DefaultHintChars, Leader: DefaultVimLeader}) || len(warnings) != 3 {
		t.Fatalf("invalid bquiVim = %#v, warnings %q", bad["bquiVim"], warnings)
	}

	for _, w := range warnings {
		if !strings.HasPrefix(w, "[ui.vim] ") {
			t.Errorf("warning %q missing [ui.vim] prefix", w)
		}
	}
}
