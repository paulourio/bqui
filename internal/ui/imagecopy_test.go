package ui

import (
	"math"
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

// fitScale finds a scale at or above heatMinScale for very wide canvases
// that fit heatMaxPixels at such a scale, and imageCopyPlan copies them.
func TestFitScaleFindsScaleForWideCanvas(t *testing.T) {
	cases := []struct {
		name         string
		w, h, scale  float64
		validWitness float64
	}{
		{
			// Wide horizontal execution/lineage graph: 669,500 x 98 pt on Retina (2x).
			// At witness s = 0.49 (>= heatMinScale = 0.25):
			//   Ceil(669500 * 0.49) * Ceil(98 * 0.49) = 328055 * 49 = 16,074,695 <= 16,777,216.
			// Even at heatMinScale = 0.25, pixels = 167375 * 25 = 4,184,375 (< 25% of 16 MiPx!).
			name:         "wide_graph_well_under_budget",
			w:            669500,
			h:            98,
			scale:        2.0,
			validWitness: 0.49,
		},
		{
			// Near-min-scale wide image: 1,325,000 x 200 pt on Retina (2x).
			// At witness s = 0.25 (== heatMinScale):
			//   Ceil(1325000 * 0.25) * Ceil(200 * 0.25) = 331250 * 50 = 16,562,500 <= 16,777,216.
			name:         "near_min_scale_wide_image",
			w:            1325000,
			h:            200,
			scale:        2.0,
			validWitness: heatMinScale,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			witnessPx := math.Ceil(tc.w*tc.validWitness) * math.Ceil(tc.h*tc.validWitness)
			if tc.validWitness < heatMinScale || witnessPx > heatMaxPixels {
				t.Fatalf("invalid witness: s=%v px=%v", tc.validWitness, witnessPx)
			}

			gotScale := fitScale(tc.w, tc.h, tc.scale)
			gotPx := math.Ceil(tc.w*gotScale) * math.Ceil(tc.h*gotScale)
			planScale, refusal := imageCopyPlan("execution graph", tc.w, tc.h, tc.scale)

			if gotScale < heatMinScale || gotScale > tc.scale || gotPx > heatMaxPixels {
				t.Fatalf("w=%.0f h=%.0f backing=%.1f: fitScale=%v (px=%.0f), want in [%v, %v] with px <= %d",
					tc.w, tc.h, tc.scale, gotScale, gotPx, heatMinScale, tc.scale, heatMaxPixels)
			}

			if planScale <= 0 || refusal != "" {
				t.Fatalf("imageCopyPlan=(%v, %q), want positive scale and empty refusal", planScale, refusal)
			}
		})
	}
}
