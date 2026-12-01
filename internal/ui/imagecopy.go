package ui

import (
	"fmt"
	"math"
)

// imageCopyPlan is the scale an image of w × h points is copied at: the
// window's backing scale, lowered to fit appkit.MaxImagePixels
// (fitScale). An image that would need less than heatMinScale is
// refused, and refusal says so, naming the limit. O(1).
func imageCopyPlan(what string, w, h, backing float64) (scale float64, refusal string) {
	if !(w >= 1 && h >= 1) || !(backing > 0) {
		return 0, "Nothing copied: the " + what + " is empty."
	}

	scale = fitScale(w, h, backing)
	if scale == 0 {
		return 0, fmt.Sprintf("Nothing copied: the %s (%.0f × %.0f pt) is too large for an image of %d megapixels, even at %.0f%%.",
			what, w, h, heatMaxPixels>>20, 100*heatMinScale/backing)
	}

	return scale, ""
}

// imageCopiedMessage is the status after copying an image of w × h
// points at scale: its size in pixels, and how much it was reduced when
// the window's backing scale did not fit the pixel cap.
func imageCopiedMessage(what string, w, h, scale, backing float64) string {
	msg := fmt.Sprintf("Copied the %s as an image (%.0f × %.0f px)", what, math.Ceil(w*scale), math.Ceil(h*scale))
	if scale < backing {
		msg += fmt.Sprintf(", reduced to %.0f%% to fit %d megapixels", 100*scale/backing, heatMaxPixels>>20)
	}

	return msg + "."
}
