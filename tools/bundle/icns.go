package main

import (
	"bytes"
	"embed"
	"encoding/binary"
	"fmt"
	"os"
)

// appIcon holds the rendered app icon PNGs (see `make app-icon`).
//
//go:embed appicon/*.png
var appIcon embed.FS

// icnsSlot is one image of an .icns file: its OSType and the PNG it holds.
type icnsSlot struct {
	typ, png string
	px       int // the PNG's width and height
}

// icnsSlots are the Retina slots only: macOS scales the closest image for
// every other size. The 16 and 32 pt slots take the simplified artwork,
// which stays legible where the full one blurs; 64 pt and up (Dock,
// Command-Tab, Finder icon view) scale the 1024 px image down. A 1x
// display (an external monitor) scales the small images down instead.
var icnsSlots = []icnsSlot{
	{"ic11", "small-32.png", 32},    // 16 pt @2x
	{"ic12", "small-64.png", 64},    // 32 pt @2x
	{"ic10", "full-1024.png", 1024}, // 512 pt @2x
}

// writeAppIcon writes the packed app icon to path.
func writeAppIcon(path string) error {
	icns, err := appIconICNS()
	if err != nil {
		return err
	}

	return os.WriteFile(path, icns, filePerm)
}

// appIconICNS packs the embedded PNGs into an .icns file: a big-endian
// "icns" header with the total length, then one (type, length, PNG) entry
// per slot, each length counting its 8-byte header.
func appIconICNS() ([]byte, error) {
	var body bytes.Buffer

	for _, s := range icnsSlots {
		png, err := appIcon.ReadFile("appicon/" + s.png)
		if err != nil {
			return nil, err
		}

		if !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) {
			return nil, fmt.Errorf("app icon %s is not a PNG", s.png)
		}

		body.WriteString(s.typ)
		_ = binary.Write(&body, binary.BigEndian, uint32(8+len(png))) //nolint:gosec // icon PNGs are small
		body.Write(png)
	}

	out := bytes.NewBufferString("icns")
	_ = binary.Write(out, binary.BigEndian, uint32(8+body.Len())) //nolint:gosec // a few hundred KiB
	out.Write(body.Bytes())

	return out.Bytes(), nil
}
