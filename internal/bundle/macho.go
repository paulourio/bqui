package bundle

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// Mach-O 32/64-bit and fat/universal magic numbers (both byte orders).
const (
	machoMagic32    uint32 = 0xfeedface
	machoCigam32    uint32 = 0xcefaedfe
	machoMagic64    uint32 = 0xfeedfacf
	machoCigam64    uint32 = 0xcffaedfe
	machoFatMagic   uint32 = 0xcafebabe
	machoFatCigam   uint32 = 0xbebafeca
	machoFatMagic64 uint32 = 0xcafebabf
	machoFatCigam64 uint32 = 0xbfbafeca
)

// isMachO reports whether path starts with a Mach-O or universal binary magic
// header, guarding auto-sync against copying scripts or truncated files over
// the bundle executable.
func isMachO(path string) bool { return checkMachO(path) == nil }

// checkMachO reads the first 4 bytes of path and returns an error unless they
// are a Mach-O or universal binary magic number.
func checkMachO(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	var hdr [4]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return fmt.Errorf("bundle: %s is not a Mach-O executable: %w", path, err)
	}

	switch binary.BigEndian.Uint32(hdr[:]) {
	case machoMagic32, machoCigam32, machoMagic64, machoCigam64,
		machoFatMagic, machoFatCigam, machoFatMagic64, machoFatCigam64:
		return nil
	default:
		return fmt.Errorf("bundle: %s is not a Mach-O executable", path)
	}
}
