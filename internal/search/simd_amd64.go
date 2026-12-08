//go:build amd64

package search

import "golang.org/x/sys/cpu"

var useAVX2 = cpu.X86.HasAVX2

//go:noescape
func indexNonASCIIAVX2(s string) int

//go:noescape
func indexNonASCIISSE2(s string) int

//go:noescape
func indexAnchorAVX2(s string, anchorLo, caseMask, hiMask byte) int

//go:noescape
func indexAnchorSSE2(s string, anchorLo, caseMask, hiMask byte) int

//go:noescape
func indexAnchorPairAVX2(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int

//go:noescape
func indexAnchorPairSSE2(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int

func indexNonASCIIImpl(s string) int {
	if len(s) >= 32 && useAVX2 {
		return indexNonASCIIAVX2(s)
	}
	if len(s) >= 16 {
		return indexNonASCIISSE2(s)
	}
	return indexNonASCIIScalar(s)
}

func indexAnchorImpl(s string, anchorLo, caseMask, hiMask byte) int {
	if len(s) >= 32 && useAVX2 {
		return indexAnchorAVX2(s, anchorLo, caseMask, hiMask)
	}
	if len(s) >= 16 {
		return indexAnchorSSE2(s, anchorLo, caseMask, hiMask)
	}
	return indexAnchorScalar(s, anchorLo, caseMask, hiMask)
}

func indexAnchorPairImpl(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int {
	limit := len(s) - gap
	if limit >= 32 && useAVX2 {
		return indexAnchorPairAVX2(s, lo0, mask0, lo1, mask1, hiMask, gap)
	}
	if limit >= 16 {
		return indexAnchorPairSSE2(s, lo0, mask0, lo1, mask1, hiMask, gap)
	}
	return indexAnchorPairScalar(s, lo0, mask0, lo1, mask1, hiMask, gap)
}
