//go:build darwin

package appkit

import (
	"errors"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// WindowInk refuses a rect with a side over maxInkSide and names the
// limit; a rect at the limit gets past the check (control).
func TestWindowInkBoundsRect(t *testing.T) {
	onMain(t, func() {
		win := NewWindow("ink-bound", MakeRect(0, 0, 600, 600))
		defer objc.Msg(win, "close")

		for _, c := range []struct {
			w, h float64
			over bool
		}{
			{maxInkSide + 1, 10, true},
			{10, maxInkSide + 1, true},
			{maxInkSide, maxInkSide, false},
		} {
			_, err := WindowInk(win, MakeRect(0, 0, c.w, c.h))
			if got := errors.Is(err, errInkRect); got != c.over {
				t.Errorf("%v×%v pt: error %v, want over the limit %v", c.w, c.h, err, c.over)
			}
		}
	})
}
