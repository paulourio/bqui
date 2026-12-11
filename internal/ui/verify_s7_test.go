package ui

import (
	"math"
	"testing"
)

// P3-24 (S7-15): fitScale must not falsely return 0 on high-aspect-ratio
// canvases that fit well within heatMaxPixels at >= heatMinScale.
func TestAuditS7_15_FitScaleFalseZeroOnHighAspectRatio(t *testing.T) {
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
