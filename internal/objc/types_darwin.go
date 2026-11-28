//go:build darwin

package objc

// Point mirrors CGPoint/NSPoint.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Size mirrors CGSize/NSSize.
type Size struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// Range mirrors NSRange.
type Range struct {
	Location uint64
	Length   uint64
}
