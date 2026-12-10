//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"testing"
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
