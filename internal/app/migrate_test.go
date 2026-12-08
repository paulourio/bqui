package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/store"
)

// legacyPrefs is settings.json's preferences before the limits moved.
func legacyPrefs(location string) store.Preferences {
	var p store.Preferences

	raw := `{"location":"` + location + `","maxBytesBilled":10000000000,"costWarningUSD":1.5,"maxSpillBytes":20000000000}`
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		panic(err)
	}

	return p
}

func TestMigratePreferences(t *testing.T) {
	dir := t.TempDir()
	user := filepath.Join(dir, "bqlang", bqconfig.FileName)

	got, ok, err := MigratePreferences(legacyPrefs("EU"), user)
	if err != nil || !ok {
		t.Fatalf("migrate = %v, %v", ok, err)
	}

	if got.Location != "EU" || got.Legacy() != (store.LegacyLimits{}) {
		t.Fatalf("preferences after migration = %+v", got)
	}

	l, err := bqconfig.NewLoader("", bqconfig.WithUserConfig(user), bqconfig.WithHome(dir))
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := l.ConfigFor(filepath.Join(dir, "lib", "q.sql"), false)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.MaxBytesBilled != 10e9 || cfg.LSP.CostWarningThresholdUSD != 1.5 {
		t.Fatalf("migrated limit %d, warning %v", cfg.MaxBytesBilled, cfg.LSP.CostWarningThresholdUSD)
	}

	if n, set, w := SpillLimit(cfg.UI); !set || n != 20e9 || w != "" {
		t.Fatalf("spill limit = %d %v %q", n, set, w)
	}

	// Nothing left to move: the file is not touched again.
	before, _ := os.ReadFile(user)

	again, ok, err := MigratePreferences(got, user)
	if err != nil || ok || again != got {
		t.Fatalf("second migration = %+v, %v, %v", again, ok, err)
	}

	if after, _ := os.ReadFile(user); string(after) != string(before) {
		t.Fatal("a second migration rewrote the file")
	}
}

func TestMigratePreferencesKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	user := filepath.Join(dir, "bqlang", bqconfig.FileName)

	if err := os.MkdirAll(filepath.Dir(user), 0o700); err != nil {
		t.Fatal(err)
	}

	// The file sets the byte limit itself, with a comment, and has no
	// spill limit or warning: the file's limit wins and the others move.
	existing := "# mine\n[cost]\nmax_bytes_billed = \"1 GB\" # my own limit\n\n[labels]\nteam = \"x\"\n"
	if err := os.WriteFile(user, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok, err := MigratePreferences(legacyPrefs("US"), user)
	if err != nil || !ok || got.Legacy() != (store.LegacyLimits{}) {
		t.Fatalf("migrate = %+v, %v, %v", got, ok, err)
	}

	b, _ := os.ReadFile(user)
	text := string(b)

	for _, want := range []string{"# mine\n", `max_bytes_billed = "1 GB" # my own limit`, "[labels]\nteam = \"x\"\n", "warn_above", "spill_limit"} {
		if !strings.Contains(text, want) {
			t.Errorf("file lacks %q:\n%s", want, text)
		}
	}

	if strings.Contains(text, "10000000000") {
		t.Errorf("the legacy byte limit overrode the file's:\n%s", text)
	}
}

func TestMigratePreferencesRetriesAFileItCannotEdit(t *testing.T) {
	dir := t.TempDir()
	user := filepath.Join(dir, "bqlang", bqconfig.FileName)

	if err := os.MkdirAll(filepath.Dir(user), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(user, []byte("[cost\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	prefs := legacyPrefs("EU")

	got, ok, err := MigratePreferences(prefs, user)
	if err == nil || ok || got.Legacy() != prefs.Legacy() {
		t.Fatalf("a broken file must keep the limits: %+v, %v, %v", got, ok, err)
	}
}

func TestSpillLimitWarnings(t *testing.T) {
	if _, ok, w := SpillLimit(map[string]any{"results": map[string]any{"spill_limit": int64(5)}}); ok || w == "" {
		t.Fatalf("a number must warn, got ok=%v %q", ok, w)
	}

	if _, ok, w := SpillLimit(nil); ok || w != "" {
		t.Fatalf("unset = %v %q", ok, w)
	}
}
