//go:build arm64

package search

//go:noescape
func indexNonASCIINEON(s string) int

//go:noescape
func indexAnchorNEON(s string, anchorLo, caseMask, hiMask byte) int

//go:noescape
func indexAnchorPairNEON(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int

func indexNonASCIIImpl(s string) int {
	if len(s) >= 16 {
		return indexNonASCIINEON(s)
	}
	return indexNonASCIIScalar(s)
}

func indexAnchorImpl(s string, anchorLo, caseMask, hiMask byte) int {
	if len(s) >= 16 {
		return indexAnchorNEON(s, anchorLo, caseMask, hiMask)
	}
	return indexAnchorScalar(s, anchorLo, caseMask, hiMask)
}

func indexAnchorPairImpl(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int {
	if len(s)-gap >= 16 {
		return indexAnchorPairNEON(s, lo0, mask0, lo1, mask1, hiMask, gap)
	}
	return indexAnchorPairScalar(s, lo0, mask0, lo1, mask1, hiMask, gap)
}
