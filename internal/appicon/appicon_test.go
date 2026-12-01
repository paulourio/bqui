package appicon

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"image/png"
	"strings"
	"testing"
)

// sources holds the SVGs and their recorded digests: the test binary
// also runs on the test Mac, without the source tree.
//
//go:embed *.svg SOURCES.sha256
var sources embed.FS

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

// TestICNS checks that every slot holds a PNG of the size its OSType
// promises, in order, with nothing else in the file.
func TestICNS(t *testing.T) {
	b, err := ICNS()
	if err != nil {
		t.Fatal(err)
	}

	entries := parseICNS(t, b)
	if len(entries) != len(Slots) {
		t.Fatalf("%d entries, want %d", len(entries), len(Slots))
	}

	for i, e := range entries {
		s := Slots[i]
		if e.typ != s.Type {
			t.Errorf("entry %d: type %q, want %q", i, e.typ, s.Type)
		}

		cfg, err := png.DecodeConfig(bytes.NewReader(e.data))
		if err != nil {
			t.Errorf("%s (%s): %v", s.Type, s.PNG, err)

			continue
		}

		if cfg.Width != s.Px || cfg.Height != s.Px {
			t.Errorf("%s (%s): %dx%d, want %dx%d", s.Type, s.PNG, cfg.Width, cfg.Height, s.Px, s.Px)
		}
	}
}

// TestRendered fails when an SVG source changed after the PNGs were
// rendered: run `make app-icon` and commit the result.
func TestRendered(t *testing.T) {
	sums, err := sources.ReadFile("SOURCES.sha256")
	if err != nil {
		t.Fatal(err)
	}

	seen := 0

	for sc := bufio.NewScanner(bytes.NewReader(sums)); sc.Scan(); {
		sum, name, ok := strings.Cut(sc.Text(), "  ")
		if !ok {
			t.Fatalf("bad SOURCES.sha256 line %q", sc.Text())
		}

		src, err := sources.ReadFile(name)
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
