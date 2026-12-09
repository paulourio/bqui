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
	"time"
)

// sources holds the recorded master digests: the test binary also runs on
// the test Mac, without the source tree.
//
//go:embed SOURCES.sha256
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

// TestICNS checks that every variant's slots hold PNGs of the size their
// OSType promises, in order, with nothing else in the file.
func TestICNS(t *testing.T) {
	var defBytes, xmasBytes []byte

	for _, v := range []Variant{Default, Christmas} {
		b, err := ICNSFor(v)
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}

		slots, err := SlotsFor(v)
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}

		entries := parseICNS(t, b)
		if len(entries) != len(slots) {
			t.Fatalf("%s: %d entries, want %d", v, len(entries), len(slots))
		}

		for i, e := range entries {
			s := slots[i]
			if e.typ != s.Type {
				t.Errorf("%s entry %d: type %q, want %q", v, i, e.typ, s.Type)
			}

			cfg, err := png.DecodeConfig(bytes.NewReader(e.data))
			if err != nil {
				t.Errorf("%s %s (%s): %v", v, s.Type, s.PNG, err)

				continue
			}

			if cfg.Width != s.Px || cfg.Height != s.Px {
				t.Errorf("%s %s (%s): %dx%d, want %dx%d", v, s.Type, s.PNG, cfg.Width, cfg.Height, s.Px, s.Px)
			}
		}

		if v == Default {
			defBytes = b
		} else {
			xmasBytes = b
		}
	}

	if b, err := ICNS(); err != nil || !bytes.Equal(b, defBytes) {
		t.Errorf("ICNS() did not match ICNSFor(Default) (err=%v)", err)
	}

	if bytes.Equal(defBytes, xmasBytes) {
		t.Error("default and Christmas .icns files are identical")
	}

	if _, err := ICNSFor("unknown"); err == nil {
		t.Error("ICNSFor(\"unknown\") succeeded, want error")
	}
}

func TestResolve(t *testing.T) {
	nov30 := time.Date(2026, time.November, 30, 23, 59, 0, 0, time.UTC)
	dec1 := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	dec25 := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	dec31 := time.Date(2026, time.December, 31, 23, 59, 0, 0, time.UTC)
	jan1 := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		pref string
		now  time.Time
		want Variant
	}{
		{Auto, nov30, Default},
		{Auto, dec1, Christmas},
		{Auto, dec25, Christmas},
		{Auto, dec31, Christmas},
		{Auto, jan1, Default},
		{"", dec25, Christmas},
		{"", jan1, Default},
		{string(Default), dec25, Default},
		{string(Christmas), nov30, Christmas},
	}

	for _, c := range cases {
		if got := Resolve(c.pref, c.now); got != c.want {
			t.Errorf("Resolve(%q, %s) = %q, want %q", c.pref, c.now.Format(time.DateOnly), got, c.want)
		}
	}
}

func TestParseVariant(t *testing.T) {
	if got, err := ParseVariant(""); err != nil || got != Default {
		t.Errorf("ParseVariant(\"\") = %q, %v; want %q, nil", got, err, Default)
	}

	if got, err := ParseVariant("default"); err != nil || got != Default {
		t.Errorf("ParseVariant(\"default\") = %q, %v; want %q, nil", got, err, Default)
	}

	if got, err := ParseVariant("christmas"); err != nil || got != Christmas {
		t.Errorf("ParseVariant(\"christmas\") = %q, %v; want %q, nil", got, err, Christmas)
	}

	if _, err := ParseVariant("auto"); err == nil {
		t.Error("ParseVariant(\"auto\") succeeded, want error")
	}
}

// TestRendered fails when a 1024 px master PNG changed after the smaller
// slots were rendered: run `make app-icon` and commit the result.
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

		src, err := pngs.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}

		got := sha256.Sum256(src)
		if hex.EncodeToString(got[:]) != sum {
			t.Errorf("%s changed since its small PNGs were rendered; run make app-icon", name)
		}

		seen++
	}

	if seen != 2 {
		t.Errorf("SOURCES.sha256 lists %d sources, want 2 (full-1024.png, christmas-1024.png)", seen)
	}
}
