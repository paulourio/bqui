//go:build amd64

package search

import (
	"bytes"
	"testing"
)

// TestAMD64SSE2MatchesScalar exercises the SSE2 assembly directly even on AVX2
// hosts so both x86-64 backends are covered by unit tests.
func TestAMD64SSE2MatchesScalar(t *testing.T) {
	t.Parallel()
	for length := 16; length < 96; length++ {
		buf := bytes.Repeat([]byte{'a'}, length)
		s := string(buf)
		if got := indexNonASCIISSE2(s); got != -1 {
			t.Fatalf("indexNonASCIISSE2 all-ASCII len=%d: got %d", length, got)
		}
		for pos := range length {
			buf[pos] = 0xC3
			s = string(buf)
			if got := indexNonASCIISSE2(s); got != pos {
				t.Fatalf("indexNonASCIISSE2 len=%d pos=%d: got %d", length, pos, got)
			}
			if got := indexAnchorSSE2(s, 'x', 0x20, 0x80); got != pos {
				t.Fatalf("indexAnchorSSE2 hi len=%d pos=%d: got %d", length, pos, got)
			}
			buf[pos] = 'X'
			s = string(buf)
			if got := indexAnchorSSE2(s, 'x', 0x20, 0x00); got != pos {
				t.Fatalf("indexAnchorSSE2 ascii len=%d pos=%d: got %d", length, pos, got)
			}
			buf[pos] = 'a'
		}
		for _, gap := range []int{1, 5, 16} {
			if length-gap < 16 {
				continue
			}
			for pos := 0; pos+gap < length; pos++ {
				buf[pos] = 'X'
				buf[pos+gap] = 'Z'
				s = string(buf)
				if got := indexAnchorPairSSE2(s, 'x', 0x20, 'z', 0x20, 0x00, gap); got != pos {
					t.Fatalf("indexAnchorPairSSE2 ascii len=%d gap=%d pos=%d: got %d", length, gap, pos, got)
				}
				if got := indexAnchorPairSSE2(s, 'x', 0x20, 'z', 0x20, 0x80, gap); got != pos {
					t.Fatalf("indexAnchorPairSSE2 hi len=%d gap=%d pos=%d: got %d", length, gap, pos, got)
				}
				buf[pos] = 'a'
				buf[pos+gap] = 'a'
			}
		}
	}
}
