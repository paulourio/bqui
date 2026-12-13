//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

func TestRunInstallAppCreatesBundle(t *testing.T) {
	t.Parallel()

	target := filepath.Join(t.TempDir(), "bqui.app")
	if err := runInstallApp(target); err != nil {
		t.Fatalf("runInstallApp: %v", err)
	}

	for _, rel := range []string{
		"Contents/Info.plist",
		"Contents/PkgInfo",
		"Contents/Resources/AppIcon.icns",
		"Contents/Resources/install-source.json",
		"Contents/MacOS/bqui",
	} {
		if _, err := os.Stat(filepath.Join(target, rel)); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}
}

func TestAcquireSingleInstanceBypassFlags(t *testing.T) {
	t.Parallel()

	if inst, fwd := acquireSingleInstance("/tmp/smoke", false, false, "default", nil); inst != nil || fwd {
		t.Fatalf("smokeDir should bypass: (%v, %v)", inst, fwd)
	}

	if inst, fwd := acquireSingleInstance("", true, false, "default", nil); inst != nil || fwd {
		t.Fatalf("fake should bypass: (%v, %v)", inst, fwd)
	}

	if inst, fwd := acquireSingleInstance("", false, true, "default", nil); inst != nil || fwd {
		t.Fatalf("newInstance should bypass: (%v, %v)", inst, fwd)
	}
}

// The first saved window opens its folder; a folder that is gone opens
// the fallback and is returned as missing; the default library ("") is
// never missing.
func TestSavedPrimaryLaunchMissingFolder(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	kept, gone := filepath.Join(tmp, "kept"), filepath.Join(tmp, "gone")

	if err := os.MkdirAll(kept, 0o750); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ saved, spec, missing string }{
		{saved: kept, spec: kept},
		{saved: gone, spec: store.DefaultLibrary, missing: gone},
		{saved: "", spec: store.DefaultLibrary},
	} {
		db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
		if err != nil {
			t.Fatal(err)
		}

		st, err := app.OpenState(app.StateOptions{DB: db})
		if err != nil {
			t.Fatal(err)
		}

		st.Window(store.FirstWindow).SetLibrary(c.saved)
		st.Window(store.FirstWindow).UpdateUI(func(*store.UIState) {})

		if err = st.Flush(); err != nil {
			t.Fatal(err)
		}

		again, err := app.OpenState(app.StateOptions{DB: db})
		if err != nil {
			t.Fatal(err)
		}

		tab, spec, missing := savedPrimaryLaunch(again, store.DefaultLibrary)
		if tab != store.FirstWindow || spec != c.spec || missing != c.missing {
			t.Errorf("saved %q: tab %q, spec %q, missing %q; want %q, %q, %q",
				c.saved, tab, spec, missing, store.FirstWindow, c.spec, c.missing)
		}

		st.Close()
		again.Close()
		_ = db.Close()
	}
}
