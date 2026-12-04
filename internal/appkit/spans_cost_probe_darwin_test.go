//go:build darwin

package appkit

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// TestSpansCostProbe times showing JSON-like text in a TextView, colored
// (the inspector's colored tier) and plain, at 16 KiB and up, to set the
// bounds of the inspector's row JSON tiers (app.RowJSONPlainBytes and its
// color bound). It compares NewTextView (tk1nc: TextKit 1, non-contiguous
// layout), the same view with contiguous layout (tk1), and a TextKit 2
// view (tk2: NSTextView's default, which the inspector used before) as a
// reference. Each step sets the text and draws the
// window; the "end" steps then also scroll to the end and draw again. A
// step stops growing once one call takes over a second. It asserts
// nothing. Run with BQUI_ROWJSON_PROBE=1 on the target machine:
//
//	BQUI_ROWJSON_PROBE=1 ./appkit.test -test.run SpansCostProbe -test.v -test.timeout 200s
//
// BQUI_ROWJSON_MAXKIB caps the size (default 8192). BQUI_SPANS_SHAPE is
// indented (one value a line, as the inspector lays out a row; the
// default), wide (five items a line), numbers (an array of one-digit
// numbers, the most color runs per byte) or longline (one string value on
// one line). BQUI_SPANS_VIEWS lists the views to time (default tk1,tk1nc,tk2).
func TestSpansCostProbe(t *testing.T) {
	if os.Getenv("BQUI_ROWJSON_PROBE") == "" {
		t.Skip("set BQUI_ROWJSON_PROBE=1 to time SetSpans step by step")
	}

	maxKiB := 8192
	if v, err := strconv.Atoi(os.Getenv("BQUI_ROWJSON_MAXKIB")); err == nil && v > 0 {
		maxKiB = v
	}

	shape := os.Getenv("BQUI_SPANS_SHAPE")
	if shape == "" {
		shape = "indented"
	}

	names := []string{"tk1", "tk1nc", "tk2"}
	if v := os.Getenv("BQUI_SPANS_VIEWS"); v != "" {
		names = strings.Split(v, ",")
	}

	var (
		win    objc.ID
		views  = map[string]*TextView{}
		colors []objc.ID
	)

	onMain(t, func() {
		SharedApplication()

		colors = []objc.ID{
			objc.Retain(RGB(0.2, 0.4, 0.8, 1)), objc.Retain(RGB(0.1, 0.6, 0.2, 1)),
			objc.Retain(RGB(0.7, 0.3, 0.1, 1)),
		}
		win = NewWindow("spans-cost-probe", MakeRect(0, 0, 440, 800))
		content := objc.Msg(win, "contentView")

		for _, n := range names {
			var tv *TextView

			switch n {
			case "tk2":
				tv = textKit2View()
			default:
				tv = NewTextView()
			}

			tv.DisableWrapping()

			if n == "tk1" {
				objc.Msg(objc.Msg(tv.View, "layoutManager"), "setAllowsNonContiguousLayout:", false)
			}

			AddFilling(content, tv.Scroll, 0)
			views[n] = tv
		}

		objc.Msg(win, "orderFront:", objc.Nil)
	})

	for _, n := range names {
		var tk2 bool

		onMain(t, func() { tk2 = objc.Msg(views[n].View, "textLayoutManager") != objc.Nil })
		t.Logf("%s: TextKit 2 %v", n, tk2)
	}

	t.Logf("shape %s", shape)

	type step struct {
		name     string
		plain    bool
		end      bool
		filled   bool
		relayout bool
		view     string
	}

	steps := []step{{name: "attributed only"}, {name: "setAttributes only"}}

	for _, plain := range []bool{false, true} {
		for _, n := range names {
			for _, end := range []bool{false, true} {
				name := n
				if plain {
					name = "plain " + name
				}

				if end {
					name += " end"
				}

				steps = append(steps, step{name: name, plain: plain, end: end, view: n})
			}

			if !plain && n == "tk1nc" {
				steps = append(steps,
					step{name: "tk1nc replace", filled: true, view: n},
					step{name: "tk1nc relayout", filled: true, relayout: true, view: n},
				)
			}
		}
	}

	slow := make(map[string]bool, len(steps))

	for kib := 16; kib <= maxKiB; kib *= 2 {
		colored, runs := jsonLikeSpans(kib<<10, colors, shape)
		prior, _ := jsonLikeSpans(kib<<10, []objc.ID{colors[1], colors[2], colors[0]}, shape)
		plain, _ := jsonLikeSpans(kib<<10, []objc.ID{objc.Nil, objc.Nil, objc.Nil}, shape)

		for _, st := range steps {
			if slow[st.name] {
				continue
			}

			spans := colored
			if st.plain {
				spans = plain
			}

			tv := views[st.view]
			if st.view == "" {
				tv = views[names[0]]
			}
			times := make([]time.Duration, 0, 4)

			for range 4 { // the first call warms up
				var d time.Duration

				onMain(t, func() {
					for n, v := range views {
						objc.Msg(v.Scroll, "setHidden:", n != st.view)
						v.SetSpans(nil)
					}

					if st.filled {
						tv.SetSpans(prior)
					}

					objc.Msg(win, "displayIfNeeded")

					start := time.Now()

					if st.view == "" {
						build := attributed
						if st.name == "setAttributes only" {
							build = attributedSetAttributes
						}

						objc.WithPool(func() { build(spans, tv.font()) })
						d = time.Since(start)

						return
					}

					if st.relayout {
						tv.ReplaceSpans(spans)
					} else {
						tv.SetSpans(spans)
					}

					objc.Msg(win, "displayIfNeeded")

					if st.end {
						objc.Msg(tv.View, "scrollToEndOfDocument:", objc.Nil)
						objc.Msg(win, "displayIfNeeded")
					}

					d = time.Since(start)
				})

				times = append(times, d)

				if d > time.Second {
					slow[st.name] = true

					break
				}
			}

			t.Logf("%5d KiB %7d runs  %-16s %s", kib, runs, st.name, probeTimes(times))
		}
	}
}

// textKit2View is NewTextView as it was before it moved to TextKit 1:
// NSTextView's scrollableTextView, which is on TextKit 2.
func textKit2View() *TextView {
	sv := objc.Msg(objc.Cls("NSTextView"), "scrollableTextView")
	tv := objc.Msg(sv, "documentView")

	objc.Msg(tv, "setEditable:", false)
	objc.Msg(tv, "setSelectable:", true)
	objc.Msg(tv, "setRichText:", false)
	objc.Msg(tv, "setDrawsBackground:", false)
	objc.Msg(tv, "setTextContainerInset:", Size{Width: 6, Height: 6})
	objc.Msg(sv, "setDrawsBackground:", false)

	return &TextView{Scroll: objc.Retain(sv), View: tv}
}

func probeTimes(ts []time.Duration) string {
	if len(ts) < 4 {
		return fmt.Sprintf("one call %v; larger sizes skipped", ts[len(ts)-1].Round(time.Millisecond))
	}

	s := slices.Clone(ts[1:])
	slices.Sort(s)

	return fmt.Sprintf("median %v  max %v", s[len(s)/2].Round(10*time.Microsecond), s[len(s)-1].Round(10*time.Microsecond))
}

// jsonLikeSpans returns about n bytes of JSON-like text in spans the way
// the inspector colors a row: keys, strings and numbers colored,
// punctuation in the label color. The shape is "indented" (one value a
// line), "wide" (five items a line) or "longline" (one key and one long
// string value on one line). It also returns the color runs.
func jsonLikeSpans(n int, colors []objc.ID, shape string) ([]Span, int) {
	if shape == "numbers" {
		spans := []Span{{Text: "["}}

		size, runs := 1, 0
		for i := 0; size < n; i++ {
			sep := ", "
			if i%26 == 25 { // a line at about 80 columns
				sep = ",\n  "
			}

			spans = append(spans, Span{Text: strconv.Itoa(i % 10), Color: colors[2]}, Span{Text: sep})
			size += 1 + len(sep)
			runs++
		}

		return append(spans, Span{Text: "]"}), runs
	}

	if shape == "longline" {
		return []Span{
			{Text: "{"},
			{Text: `"blob"`, Color: colors[0]},
			{Text: ": "},
			{Text: `"` + strings.Repeat("abcdefgh", n/8) + `"`, Color: colors[1]},
			{Text: "}"},
		}, 2
	}

	var spans []Span

	size, runs := 0, 0

	for i := 0; size < n; i++ {
		item := []Span{
			{Text: "{"},
			{Text: `"sku"`, Color: colors[0]},
			{Text: ": "},
			{Text: fmt.Sprintf(`"SKU-%05d"`, i), Color: colors[1]},
			{Text: ", "},
			{Text: `"qty"`, Color: colors[0]},
			{Text: ": "},
			{Text: strconv.Itoa(i), Color: colors[2]},
			{Text: ", "},
			{Text: `"note"`, Color: colors[0]},
			{Text: ": "},
			{Text: `"a short note"`, Color: colors[1]},
			{Text: "}, "},
		}

		switch {
		case shape == "indented":
			for k := range item {
				switch item[k].Text {
				case "{":
					item[k].Text = "  {\n    "
				case ", ":
					item[k].Text = ",\n    "
				case "}, ":
					item[k].Text = "\n  },\n"
				}
			}
		case i%5 == 4: // five items a line
			item[len(item)-1].Text = "},\n"
		}

		for _, sp := range item {
			size += len(sp.Text)
		}

		runs += 6
		spans = append(spans, item...)
	}

	return spans, runs
}

// attributedSetAttributes is attributed with setAttributes:range: and
// one {font, color} dictionary per color instead of addAttribute.
func attributedSetAttributes(spans []Span, font objc.ID) objc.ID {
	text, runs, _ := spanRuns(spans)
	out := objc.MsgIDs(objc.Msg(objc.Cls("NSMutableAttributedString"), "alloc"),
		"initWithString:attributes:", objc.String(text), spanAttributes(font))

	fontKey, colorKey := attributeKeys()
	dicts := map[objc.ID]objc.ID{}

	for _, r := range runs {
		d, ok := dicts[r.color]
		if !ok {
			d = objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObjects:forKeys:",
				objc.Array(font, r.color), objc.Array(fontKey, colorKey))
			dicts[r.color] = d
		}

		objc.Msg(out, "setAttributes:range:", d, r.rng)
	}

	return objc.Msg(out, "autorelease")
}
