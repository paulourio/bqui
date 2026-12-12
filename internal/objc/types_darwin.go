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

// Rect mirrors CGRect/NSRect.
type Rect struct {
	Origin Point `json:"origin"`
	Size   Size  `json:"size"`
}

// EdgeInsets mirrors NSEdgeInsets.
type EdgeInsets struct {
	Top, Left, Bottom, Right float64
}

// Range mirrors NSRange.
type Range struct {
	Location uint64
	Length   uint64
}
