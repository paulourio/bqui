package search

import (
	"bytes"
	"testing"
)

func TestIndexNonASCIIMatchesScalar(t *testing.T) {
	t.Parallel()
	for length := range 160 {
		base := bytes.Repeat([]byte{'a'}, length)
		s := string(base)
		if got, want := IndexNonASCII(s), indexNonASCIIScalar(s); got != want || got != -1 {
			t.Fatalf("all-ASCII len=%d: got %d, want %d", length, got, want)
		}
		for pos := range length {
			base[pos] = 0xC3
			s = string(base)
			if got, want := IndexNonASCII(s), indexNonASCIIScalar(s); got != want || got != pos {
				t.Fatalf("len=%d pos=%d: got %d, want %d", length, pos, got, want)
			}
			base[pos] = 'a'
		}
		if length >= 2 {
			base[length-1] = 0x80
			base[length/2] = 0xFF
			s = string(base)
			if got, want := IndexNonASCII(s), indexNonASCIIScalar(s); got != want || got != length/2 {
				t.Fatalf("multi len=%d: got %d, want %d", length, got, want)
			}
		}
	}
}

func TestIndexAnchorMatchesScalar(t *testing.T) {
	t.Parallel()
	cases := []struct {
		anchorLo     byte
		caseless     bool
		stopNonASCII bool
		hitByte      byte
	}{
		{'x', false, false, 'X'},
		{'x', false, false, 'x'},
		{'x', false, true, 'X'},
		{'x', false, true, 0xC3},
		{'_', true, false, '_'},
		{'_', true, true, '_'},
		{'_', true, true, 0xE2},
	}
	for _, tc := range cases {
		var caseMask, hiMask byte
		if !tc.caseless {
			caseMask = 0x20
		}
		if tc.stopNonASCII {
			hiMask = 0x80
		}
		for length := range 135 {
			buf := bytes.Repeat([]byte{'a'}, length)
			s := string(buf)
			if got, want := IndexAnchor(s, tc.anchorLo, tc.caseless, tc.stopNonASCII), indexAnchorScalar(s, tc.anchorLo, caseMask, hiMask); got != want {
				t.Fatalf("absent %+v len=%d: got %d, want %d", tc, length, got, want)
			}
			for pos := range length {
				buf[pos] = tc.hitByte
				s = string(buf)
				got := IndexAnchor(s, tc.anchorLo, tc.caseless, tc.stopNonASCII)
				want := indexAnchorScalar(s, tc.anchorLo, caseMask, hiMask)
				if got != want {
					t.Fatalf("hit %+v len=%d pos=%d: got %d, want %d", tc, length, pos, got, want)
				}
				buf[pos] = 'a'
			}
		}
	}
}

func TestIndexAnchorPairMatchesScalar(t *testing.T) {
	t.Parallel()
	gaps := []int{1, 2, 3, 7, 15, 16, 17, 31, 32, 33}
	for _, gap := range gaps {
		for _, stopNonASCII := range []bool{false, true} {
			for length := range 96 {
				buf := bytes.Repeat([]byte{'a'}, length)
				check := func(tag string) {
					s := string(buf)
					got := IndexAnchorPair(s, 'x', false, 'z', false, gap, stopNonASCII)
					var hiMask byte
					if stopNonASCII {
						hiMask = 0x80
					}
					want := indexAnchorPairScalar(s, 'x', 0x20, 'z', 0x20, hiMask, gap)
					if want < 0 && stopNonASCII {
						limit := max(0, len(s)-gap)
						if j := indexNonASCIIScalar(s[limit:]); j >= 0 {
							want = limit + j
						}
					}
					if got != want {
						t.Fatalf("%s gap=%d stop=%v len=%d: got %d, want %d", tag, gap, stopNonASCII, length, got, want)
					}
				}
				check("absent")
				for pos := 0; pos+gap < length; pos++ {
					// False positive on first byte only
					buf[pos] = 'X'
					check("first-only")
					// Full pair hit
					buf[pos+gap] = 'Z'
					check("pair")
					buf[pos] = 'a'
					buf[pos+gap] = 'a'
				}
				if stopNonASCII {
					for pos := range length {
						buf[pos] = 0xC3
						check("nonascii")
						buf[pos] = 'a'
					}
				}
			}
		}
	}
}

func FuzzSIMDEquivalence(f *testing.F) {
	f.Add([]byte("SELECT descrição FROM cartão WHERE cidade = 'São Paulo'"), byte('c'), byte('o'), 5)
	f.Add(bytes.Repeat([]byte("a"), 100), byte('z'), byte('x'), 16)
	// Regression: adjacent 0x00/0x01 XOR lanes must not borrow across SWAR bytes.
	f.Add([]byte("00000000000000C000de0"), byte('c'), byte('d'), 5)
	f.Fuzz(func(t *testing.T, data []byte, b0, b1 byte, gap int) {
		s := string(data)
		if got, want := IndexNonASCII(s), indexNonASCIIScalar(s); got != want {
			t.Fatalf("IndexNonASCII: got %d, want %d", got, want)
		}
		caseless0 := b0 < 'a' || b0 > 'z'
		caseless1 := b1 < 'a' || b1 > 'z'
		var m0, m1 byte
		if !caseless0 {
			m0 = 0x20
		}
		if !caseless1 {
			m1 = 0x20
		}
		for _, stop := range []bool{false, true} {
			var hi byte
			if stop {
				hi = 0x80
			}
			if got, want := IndexAnchor(s, b0, caseless0, stop), indexAnchorScalar(s, b0, m0, hi); got != want {
				t.Fatalf("IndexAnchor(stop=%v): got %d, want %d", stop, got, want)
			}
			if gap >= 1 && gap <= 64 {
				got := IndexAnchorPair(s, b0, caseless0, b1, caseless1, gap, stop)
				want := indexAnchorPairScalar(s, b0, m0, b1, m1, hi, gap)
				if want < 0 && stop {
					limit := max(0, len(s)-gap)
					if j := indexNonASCIIScalar(s[limit:]); j >= 0 {
						want = limit + j
					}
				}
				if got != want {
					t.Fatalf("IndexAnchorPair(gap=%d, stop=%v): got %d, want %d", gap, stop, got, want)
				}
			}
		}
	})
}
