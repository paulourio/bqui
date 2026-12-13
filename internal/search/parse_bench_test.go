package search

import (
	"strings"
	"testing"
)

// BenchmarkParse parses a typical typed query and a pasted adversarial one
// of 4 KiB of qualifier-like tokens. It uses only Parse, so it also runs
// against versions without the input cap.
func BenchmarkParse(b *testing.B) {
	for _, bc := range []struct {
		name, input string
	}{
		{"typical", "orders tb:daily -stg"},
		{"adversarial4KiB", strings.Repeat("a: ", (4<<10)/3)},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(bc.input)))

			for b.Loop() {
				Parse(bc.input, grammar)
			}
		})
	}
}
