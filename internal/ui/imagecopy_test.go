package ui

import (
	"strings"
	"testing"
)

// TestImageCopyPlan crosses the pixel cap: a pane-sized chart copies at
// the window's scale (control), a large graph at a lower one, and a
// graph past the lowest scale is refused with the limit named.
func TestImageCopyPlan(t *testing.T) {
	// 2896 × 1448 pt at 2× is 5792 × 2896 px, just under 16 MiP.
	if s, why := imageCopyPlan("chart", 2896, 1448, 2); s != 2 || why != "" {
		t.Errorf("under the cap: scale %v, refusal %q; want 2 and none", s, why)
	}

	s, why := imageCopyPlan("execution graph", 4000, 3000, 2)
	if why != "" || s >= 2 || s < 1 {
		t.Errorf("over the cap at 2×: scale %v, refusal %q; want between 1 and 2", s, why)
	}

	msg := imageCopiedMessage("execution graph", 4000, 3000, s, 2)
	if !strings.Contains(msg, "reduced to") || !strings.Contains(msg, "16 megapixels") {
		t.Errorf("message %q does not say it was reduced to fit 16 megapixels", msg)
	}

	if msg := imageCopiedMessage("chart", 300, 200, 2, 2); msg != "Copied the chart as an image (600 × 400 px)." {
		t.Errorf("message at full scale = %q", msg)
	}

	if s, why := imageCopyPlan("execution graph", 20000, 20000, 2); s != 0 || !strings.Contains(why, "16 megapixels") {
		t.Errorf("past the lowest scale: scale %v, refusal %q; want 0 and the limit named", s, why)
	}

	for _, c := range [][3]float64{{0, 10, 2}, {10, 0.5, 2}, {10, 10, 0}} {
		if s, why := imageCopyPlan("chart", c[0], c[1], c[2]); s != 0 || why == "" {
			t.Errorf("imageCopyPlan(%v) = %v, %q; want a refusal", c, s, why)
		}
	}
}
