package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/store"
)

func TestMigratePreferences(t *testing.T) {
	dir := t.TempDir()
	user := filepath.Join(dir, "bqlang", bqconfig.FileName)
	prefs := store.Preferences{Location: "EU", MaxBytesBilled: 10e9, CostWarningUSD: 1.5, MaxSpillBytes: 20e9}

	got, ok, err := MigratePreferences(prefs, user)
	if err != nil || !ok {
		t.Fatalf("migrate = %v, %v", ok, err)
	}

	if got.Location != "EU" || got.MaxBytesBilled != 0 || got.CostWarningUSD != 0 || got.MaxSpillBytes != 0 {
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

	// An existing user file is never touched, and the preferences stay.
	again, ok, err := MigratePreferences(prefs, user)
	if err != nil || ok || again != prefs {
		t.Fatalf("second migration = %+v, %v, %v", again, ok, err)
	}

	before, _ := os.ReadFile(user)
	if err := EnsureUserConfig(user); err != nil {
		t.Fatal(err)
	}

	if after, _ := os.ReadFile(user); string(after) != string(before) {
		t.Fatal("EnsureUserConfig rewrote an existing file")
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
