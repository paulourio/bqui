package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// iconSources holds the SVGs and their recorded digests: the test binary
// also runs in the VM, without the source tree.
//
//go:embed appicon/*.svg appicon/SOURCES.sha256
var iconSources embed.FS

type icnsEntry struct {
	typ  string
	data []byte
}

// parseICNS splits an .icns file into its entries, checking the lengths.
func parseICNS(t *testing.T, b []byte) []icnsEntry {
	t.Helper()

	if len(b) < 8 || string(b[:4]) != "icns" {
		t.Fatalf("no icns header")
	}

	if n := binary.BigEndian.Uint32(b[4:8]); int(n) != len(b) {
		t.Fatalf("header length %d, file length %d", n, len(b))
	}

	var out []icnsEntry

	for rest := b[8:]; len(rest) > 0; {
		if len(rest) < 8 {
			t.Fatalf("truncated entry header (%d bytes left)", len(rest))
		}

		n := int(binary.BigEndian.Uint32(rest[4:8]))
		if n < 8 || n > len(rest) {
			t.Fatalf("entry %q length %d with %d bytes left", rest[:4], n, len(rest))
		}

		out = append(out, icnsEntry{typ: string(rest[:4]), data: rest[8:n]})
		rest = rest[n:]
	}

	return out
}

// TestAppIconICNS checks that every slot holds a PNG of the size its
// OSType promises, in order, with nothing else in the file.
func TestAppIconICNS(t *testing.T) {
	b, err := appIconICNS()
	if err != nil {
		t.Fatal(err)
	}

	entries := parseICNS(t, b)
	if len(entries) != len(icnsSlots) {
		t.Fatalf("%d entries, want %d", len(entries), len(icnsSlots))
	}

	for i, e := range entries {
		s := icnsSlots[i]
		if e.typ != s.typ {
			t.Errorf("entry %d: type %q, want %q", i, e.typ, s.typ)
		}

		cfg, err := png.DecodeConfig(bytes.NewReader(e.data))
		if err != nil {
			t.Errorf("%s (%s): %v", s.typ, s.png, err)

			continue
		}

		if cfg.Width != s.px || cfg.Height != s.px {
			t.Errorf("%s (%s): %dx%d, want %dx%d", s.typ, s.png, cfg.Width, cfg.Height, s.px, s.px)
		}
	}
}

// TestBundleHasAppIcon checks that the bundle carries the icon and that
// Info.plist names it.
func TestBundleHasAppIcon(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "bqui-bin")

	if err := os.WriteFile(exe, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	app := filepath.Join(dir, "bqui.app")
	if err := build(exe, app, "", bundleInfo{Name: "bqui", Exe: "bqui", ID: "x.y", Version: "1.0.0", MinOS: "26.0"}); err != nil {
		t.Fatal(err)
	}

	icns, err := os.ReadFile(filepath.Join(app, "Contents", "Resources", "AppIcon.icns"))
	if err != nil {
		t.Fatal(err)
	}

	if want, _ := appIconICNS(); !bytes.Equal(icns, want) {
		t.Error("AppIcon.icns differs from the packed icon")
	}

	plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(plist), "<key>CFBundleIconFile</key><string>AppIcon</string>") {
		t.Error("Info.plist does not name AppIcon as CFBundleIconFile")
	}
}

// TestAppIconRendered fails when an SVG source changed after the PNGs
// were rendered: run `make app-icon` and commit the result.
func TestAppIconRendered(t *testing.T) {
	sums, err := iconSources.ReadFile("appicon/SOURCES.sha256")
	if err != nil {
		t.Fatal(err)
	}

	seen := 0

	for sc := bufio.NewScanner(bytes.NewReader(sums)); sc.Scan(); {
		sum, name, ok := strings.Cut(sc.Text(), "  ")
		if !ok {
			t.Fatalf("bad SOURCES.sha256 line %q", sc.Text())
		}

		src, err := iconSources.ReadFile("appicon/" + name)
		if err != nil {
			t.Fatal(err)
		}

		got := sha256.Sum256(src)
		if hex.EncodeToString(got[:]) != sum {
			t.Errorf("%s changed since its PNGs were rendered; run make app-icon", name)
		}

		seen++
	}

	if seen != 2 {
		t.Errorf("SOURCES.sha256 lists %d sources, want 2 (appicon.svg, appicon-small.svg)", seen)
	}
}
