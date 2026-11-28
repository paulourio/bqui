//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestAttributedMatchesPerSpan checks that the one-pass span builder gives
// the same attributed string as building it span by span.
func TestAttributedMatchesPerSpan(t *testing.T) {
	onMain(t, func() {
		red := objc.Retain(RGB(0.8, 0.1, 0.1, 1))
		blue := objc.Retain(RGB(0.1, 0.2, 0.9, 1))

		defer objc.Release(red)
		defer objc.Release(blue)

		cases := []struct {
			name  string
			spans []Span
		}{
			{"ascii", []Span{{Text: `{"key"`, Color: red}, {Text: ": "}, {Text: "42", Color: blue}, {Text: "}"}}},
			{"emoji", []Span{{Text: "😀 smile", Color: red}, {Text: " 🎉🎉", Color: blue}, {Text: "end"}}},
			{"cjk", []Span{{Text: "日本語", Color: red}, {Text: "テキスト"}, {Text: "中文", Color: blue}}},
			{"empty", nil},
			{"empty spans", []Span{{Text: ""}, {Text: "", Color: red}, {Text: "x", Color: red}, {Text: ""}}},
			{"nil colors only", []Span{{Text: "plain "}, {Text: "text"}}},
			{"adjacent equal colors", []Span{{Text: "ab", Color: red}, {Text: "cd", Color: red}, {Text: "ef", Color: blue}, {Text: "😀", Color: blue}}},
			{"invalid utf-8", []Span{{Text: "ok ", Color: red}, {Text: "bad\xff\xfe", Color: blue}, {Text: " after", Color: red}}},
			{"nul", []Span{{Text: "before\x00after", Color: red}, {Text: " next"}, {Text: "\x00gone", Color: blue}, {Text: "!", Color: blue}}},
			{"bom", []Span{{Text: "\ufefffirst", Color: red}, {Text: "\ufeffsecond", Color: blue}, {Text: "mid\ufeffdle"}}},
			{"bom after the start", []Span{{Text: "first", Color: red}, {Text: "\ufeffsecond", Color: blue}, {Text: "\ufeff"}, {Text: "x"}, {Text: "\ufeff\ufeffdouble", Color: red}}},
			{"combining", []Span{{Text: "e\u0301", Color: red}, {Text: "a\u0308o", Color: blue}}},
		}

		for _, font := range []objc.ID{fontOf(false, false), fontOf(true, false), fontOf(false, true)} {
			for _, c := range cases {
				objc.WithPool(func() {
					got := attributed(c.spans, font)
					want := attributedPerSpan(c.spans, font)

					if !objc.Send[bool](got, "isEqualToAttributedString:", want) {
						t.Errorf("%s: attributed = %s\nwant %s", c.name,
							objc.GoString(objc.Msg(got, "description")), objc.GoString(objc.Msg(want, "description")))
					}
				})
			}
		}
	})
}

func fontOf(italic, mono bool) objc.ID {
	regular, it, mo := gridFonts()

	switch {
	case italic:
		return it
	case mono:
		return mo
	}

	return regular
}
