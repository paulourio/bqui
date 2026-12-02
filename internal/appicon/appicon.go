// Package appicon holds bqui's app icon. tools/bundle writes it into the
// bundle as AppIcon.icns; an executable run outside a bundle (installed
// with go install) sets it as the Dock icon at launch.
package appicon

import (
	"bytes"
	"embed"
	"encoding/binary"
	"fmt"
)

// pngs holds the rendered icon PNGs (see `make app-icon`).
//
//go:embed *.png
var pngs embed.FS

// Slot is one image of an .icns file: its OSType and the PNG it holds.
type Slot struct {
	Type, PNG string
	Px        int // the PNG's width and height
}

// Slots are the Retina slots only: macOS scales the closest image for
// every other size. The 16 and 32 pt slots take the simplified artwork,
// which stays legible where the full one blurs; 64 pt and up (Dock,
// Command-Tab, Finder icon view) scale the 1024 px image down. A 1x
// display (an external monitor) scales the small images down instead.
var Slots = []Slot{
	{"ic11", "small-32.png", 32},    // 16 pt @2x
	{"ic12", "small-64.png", 64},    // 32 pt @2x
	{"ic10", "full-1024.png", 1024}, // 512 pt @2x
}

// ICNS packs the embedded PNGs into an .icns file: a big-endian "icns"
// header with the total length, then one (type, length, PNG) entry per
// slot, each length counting its 8-byte header.
func ICNS() ([]byte, error) {
	var body bytes.Buffer

	for _, s := range Slots {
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
	_ = binary.Write(out, binary.BigEndian, uint32(8+body.Len())) //nolint:gosec // a few hundred KiB
	out.Write(body.Bytes())

	return out.Bytes(), nil
}
