//go:build !amd64 && !arm64

package search

func indexNonASCIIImpl(s string) int {
	return indexNonASCIIScalar(s)
}

func indexAnchorImpl(s string, anchorLo, caseMask, hiMask byte) int {
	return indexAnchorScalar(s, anchorLo, caseMask, hiMask)
}

func indexAnchorPairImpl(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int {
	return indexAnchorPairScalar(s, lo0, mask0, lo1, mask1, hiMask, gap)
}
