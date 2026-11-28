//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// freshWidth measures text with a newly built font and attribute dictionary.
func freshWidth(text string, font objc.ID) float64 {
	fontKey, _ := attributeKeys()
	attrs := objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", font, fontKey)

	return objc.Send[Size](objc.String(text), "sizeWithAttributes:", attrs).Width
}

// TestMeasureCachedAttributes checks that the cached measuring attributes
// give the widths of freshly built ones, also after the grid font changes.
func TestMeasureCachedAttributes(t *testing.T) {
	onMain(t, func() {
		orig := GridFontSize()
		defer SetGridFontSize(orig)

		texts := []string{"x", "1234567890", "Ångström 日本語 😀", "a much longer value with spaces"}

		for _, size := range []float64{orig, 20} {
			SetGridFontSize(size)

			objc.WithPool(func() {
				regular := objc.Msg(objc.Cls("NSFont"), "monospacedDigitSystemFontOfSize:weight:", GridFontSize(), 0.0)
				mono := objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", GridFontSize()-1, 0.0)
				header := objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", headerFontSize)

				for _, text := range texts {
					cases := []struct {
						name string
						got  float64
						font objc.ID
					}{
						{"regular", MeasureGridTextWidth(text, false), regular},
						{"mono", MeasureGridTextWidth(text, true), mono},
						{"text regular", TextWidth(text, FontRegular), regular},
						{"text mono", TextWidth(text, FontMono), mono},
						{"header", TextWidth(text, FontHeader), header},
					}

					for _, c := range cases {
						if want := freshWidth(text, c.font); c.got != want || want <= 0 {
							t.Errorf("size %v %s width(%q) = %v, want %v", size, c.name, text, c.got, want)
						}
					}
				}
			})
		}
	})
}

// measureAllocs is the most Go allocations one auto-fit width measurement
// may cost: the NSString (its C copy and the send that keeps it pinned),
// and the boxed attributes argument with its argument slice.
const measureAllocs = 4

func TestMeasureAllocs(t *testing.T) {
	skipInSafeMode(t)
	onMain(t, func() {
		for _, mono := range []bool{false, true} {
			MeasureGridTextWidth("warm", mono)

			got := testing.AllocsPerRun(200, func() { MeasureGridTextWidth("2024-01-02 03:04:05 UTC", mono) })
			if got > measureAllocs {
				t.Errorf("MeasureGridTextWidth(mono=%v): %v allocs per call, want <= %v", mono, got, measureAllocs)
			}
		}

		TextWidth("warm", FontHeader)

		if got := testing.AllocsPerRun(200, func() { TextWidth("column_name", FontHeader) }); got > measureAllocs {
			t.Errorf("TextWidth(header): %v allocs per call, want <= %v", got, measureAllocs)
		}
	})
}
