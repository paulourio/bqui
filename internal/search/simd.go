package search

import (
	"math/bits"
	"strings"
	"unicode/utf8"
)

const (
	swarLoOnes = 0x0101010101010101
	swarHiBits = 0x8080808080808080
)

// IndexNonASCII returns the byte index of the first non-ASCII byte (>= 0x80)
// in s, or -1 if s is pure ASCII.
func IndexNonASCII(s string) int {
	return indexNonASCIIImpl(s)
}

// IndexAnchor returns the first index i in s where s[i] matches anchorLo
// (exact when caseless is true, or (s[i]|0x20) == anchorLo when caseless is
// false), or where s[i] >= 0x80 when stopNonASCII is true. Returns -1 if none.
func IndexAnchor(s string, anchorLo byte, caseless, stopNonASCII bool) int {
	if caseless && !stopNonASCII {
		return strings.IndexByte(s, anchorLo)
	}
	var caseMask, hiMask byte
	if !caseless {
		caseMask = 0x20
	}
	if stopNonASCII {
		hiMask = 0x80
	}
	return indexAnchorImpl(s, anchorLo, caseMask, hiMask)
}

// IndexAnchorPair returns the first index i in s (0 <= i < len(s)-gap) where
// s[i] matches lo0 and s[i+gap] matches lo1 (case-insensitively unless the
// corresponding caseless flag is true), or the first byte >= 0x80 in s when
// stopNonASCII is true. Requires gap >= 1.
func IndexAnchorPair(s string, lo0 byte, caseless0 bool, lo1 byte, caseless1 bool, gap int, stopNonASCII bool) int {
	if gap <= 0 {
		return IndexAnchor(s, lo0, caseless0, stopNonASCII)
	}
	limit := len(s) - gap
	if limit <= 0 {
		if stopNonASCII {
			return IndexNonASCII(s)
		}
		return -1
	}
	var mask0, mask1, hiMask byte
	if !caseless0 {
		mask0 = 0x20
	}
	if !caseless1 {
		mask1 = 0x20
	}
	if stopNonASCII {
		hiMask = 0x80
	}
	if idx := indexAnchorPairImpl(s, lo0, mask0, lo1, mask1, hiMask, gap); idx >= 0 {
		return idx
	}
	if stopNonASCII {
		if j := IndexNonASCII(s[limit:]); j >= 0 {
			return limit + j
		}
	}
	return -1
}

// indexNonASCIIScalar is the portable SWAR reference implementation of IndexNonASCII.
func indexNonASCIIScalar(s string) int {
	i := 0
	for i+8 <= len(s) {
		w := uint64(s[i]) | uint64(s[i+1])<<8 | uint64(s[i+2])<<16 | uint64(s[i+3])<<24 |
			uint64(s[i+4])<<32 | uint64(s[i+5])<<40 | uint64(s[i+6])<<48 | uint64(s[i+7])<<56
		if hits := w & swarHiBits; hits != 0 {
			return i + (bits.TrailingZeros64(hits) >> 3)
		}
		i += 8
	}
	for ; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return i
		}
	}
	return -1
}

// indexAnchorScalar is the portable SWAR reference implementation of IndexAnchor.
func indexAnchorScalar(s string, anchorLo, caseMask, hiMask byte) int {
	if caseMask == 0 && hiMask == 0 {
		return strings.IndexByte(s, anchorLo)
	}
	mask := uint64(anchorLo) * swarLoOnes
	cmask := uint64(caseMask) * swarLoOnes
	i := 0
	for i+8 <= len(s) {
		w := uint64(s[i]) | uint64(s[i+1])<<8 | uint64(s[i+2])<<16 | uint64(s[i+3])<<24 |
			uint64(s[i+4])<<32 | uint64(s[i+5])<<40 | uint64(s[i+6])<<48 | uint64(s[i+7])<<56
		diff := (w | cmask) ^ mask
		hits := ((diff - swarLoOnes) &^ diff) & swarHiBits
		if hiMask != 0 {
			hits |= w & swarHiBits
		}
		if hits != 0 {
			return i + (bits.TrailingZeros64(hits) >> 3)
		}
		i += 8
	}
	for ; i < len(s); i++ {
		b := s[i]
		if (b|caseMask) == anchorLo || (hiMask != 0 && b >= utf8.RuneSelf) {
			return i
		}
	}
	return -1
}

// swarZeroBytes returns a word with bit 7 set in each lane of x that is 0x00,
// with zero carry or borrow between byte lanes (safe for lane-wise AND).
func swarZeroBytes(x uint64) uint64 {
	const lo7 = 0x7f7f7f7f7f7f7f7f
	return ^(((x & lo7) + lo7) | x) & swarHiBits
}

// indexAnchorPairScalar is the portable SWAR reference implementation of
// indexAnchorPairImpl (scans 0 <= i < len(s)-gap).
func indexAnchorPairScalar(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int {
	limit := len(s) - gap
	if limit <= 0 {
		return -1
	}
	m0 := uint64(lo0) * swarLoOnes
	c0 := uint64(mask0) * swarLoOnes
	m1 := uint64(lo1) * swarLoOnes
	c1 := uint64(mask1) * swarLoOnes
	i := 0
	for i+8 <= limit {
		j := i + gap
		w0 := uint64(s[i]) | uint64(s[i+1])<<8 | uint64(s[i+2])<<16 | uint64(s[i+3])<<24 |
			uint64(s[i+4])<<32 | uint64(s[i+5])<<40 | uint64(s[i+6])<<48 | uint64(s[i+7])<<56
		w1 := uint64(s[j]) | uint64(s[j+1])<<8 | uint64(s[j+2])<<16 | uint64(s[j+3])<<24 |
			uint64(s[j+4])<<32 | uint64(s[j+5])<<40 | uint64(s[j+6])<<48 | uint64(s[j+7])<<56
		h0 := swarZeroBytes((w0 | c0) ^ m0)
		h1 := swarZeroBytes((w1 | c1) ^ m1)
		hits := h0 & h1
		if hiMask != 0 {
			hits |= w0 & swarHiBits
		}
		if hits != 0 {
			return i + (bits.TrailingZeros64(hits) >> 3)
		}
		i += 8
	}
	for ; i < limit; i++ {
		b0 := s[i]
		if (hiMask != 0 && b0 >= utf8.RuneSelf) || ((b0|mask0) == lo0 && (s[i+gap]|mask1) == lo1) {
			return i
		}
	}
	return -1
}
