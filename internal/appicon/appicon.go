// Package appicon holds bqui's app icon variants (default and Christmas).
// tools/bundle writes the chosen variant into the bundle as AppIcon.icns;
// the app sets it as the Dock icon at launch when running outside a bundle
// or when the user's icon preference resolves to a different variant.
package appicon

import (
	"bytes"
	"embed"
	"encoding/binary"
	"fmt"
	"time"
)

// pngs holds the rendered icon PNGs (see `make app-icon`).
//
//go:embed *.png
var pngs embed.FS

// Variant names one of bqui's embedded app icons.
type Variant string

const (
	// Default is the regular capybara app icon.
	Default Variant = "default"
	// Christmas is the holiday capybara app icon.
	Christmas Variant = "christmas"
)

// Auto selects Christmas during December and Default the rest of the year.
const Auto = "auto"

// Slot is one image of an .icns file: its OSType and the PNG it holds.
type Slot struct {
	Type, PNG string
	Px        int // the PNG's width and height
}

// Slots are the Retina slots for the default icon: macOS scales the closest
// image for every other size.
var Slots = []Slot{
	{"ic11", "small-32.png", 32},    // 16 pt @2x
	{"ic12", "small-64.png", 64},    // 32 pt @2x
	{"ic10", "full-1024.png", 1024}, // 512 pt @2x
}

var christmasSlots = []Slot{
	{"ic11", "christmas-32.png", 32},     // 16 pt @2x
	{"ic12", "christmas-64.png", 64},     // 32 pt @2x
	{"ic10", "christmas-1024.png", 1024}, // 512 pt @2x
}

// ParseVariant parses a build or flag icon name ("", "default", "christmas").
func ParseVariant(name string) (Variant, error) {
	switch name {
	case "", string(Default):
		return Default, nil
	case string(Christmas):
		return Christmas, nil
	default:
		return "", fmt.Errorf("unknown app icon %q (want %q or %q)", name, Default, Christmas)
	}
}

// Resolve turns a user preference ("auto", "default", "christmas") and the
// current time into the concrete icon variant to display.
func Resolve(pref string, now time.Time) Variant {
	switch pref {
	case string(Christmas):
		return Christmas
	case string(Default):
		return Default
	default:
		if now.Month() == time.December {
			return Christmas
		}

		return Default
	}
}

// SlotsFor returns the .icns slots for v (treating "" as Default).
func SlotsFor(v Variant) ([]Slot, error) {
	switch v {
	case "", Default:
		return Slots, nil
	case Christmas:
		return christmasSlots, nil
	default:
		return nil, fmt.Errorf("unknown app icon %q", v)
	}
}

// ICNS packs the default icon's embedded PNGs into an .icns file.
func ICNS() ([]byte, error) {
	return ICNSFor(Default)
}

// ICNSFor packs v's embedded PNGs into an .icns file: a big-endian "icns"
// header with the total length, then one (type, length, PNG) entry per
// slot, each length counting its 8-byte header.
func ICNSFor(v Variant) ([]byte, error) {
	slots, err := SlotsFor(v)
	if err != nil {
		return nil, err
	}

	var body bytes.Buffer

	for _, s := range slots {
		png, err := pngs.ReadFile(s.PNG)
		if err != nil {
			return nil, err
		}

		if !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) {
			return nil, fmt.Errorf("app icon %s is not a PNG", s.PNG)
		}

		body.WriteString(s.Type)
		_ = binary.Write(&body, binary.BigEndian, uint32(8+len(png))) //nolint:gosec // icon PNGs are small
		body.Write(png)
	}

	out := bytes.NewBufferString("icns")
	_ = binary.Write(out, binary.BigEndian, uint32(8+body.Len())) //nolint:gosec // a couple MiB at most
	out.Write(body.Bytes())

	return out.Bytes(), nil
}
