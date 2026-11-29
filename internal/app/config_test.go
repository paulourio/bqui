package app

import (
	"os"
	"path/filepath"
	"reflect"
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
	if err := ApplyConfig(cfg, &req); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"owner": "pat", "cost_center": "cc-1", "analysis": "q4"}
	if !reflect.DeepEqual(req.Labels, want) {
		t.Fatalf("labels = %v, want %v", req.Labels, want)
	}

	if req.MaxBytesBilled != 10e9 {
		t.Fatalf("limit = %d, want the strictest, 10 GB", req.MaxBytesBilled)
	}

	dev := bq.QueryRequest{Project: "acme-dev"}
	if err := ApplyConfig(cfg, &dev); err != nil {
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
}
