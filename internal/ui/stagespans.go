package ui

import (
	"math"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/plan"
)

// stepSpan is one run of a plan step as the stage panel and Exec
// Details draw it: SQL text of one kind, or a variable chip with its
// colour index, tooltip and selection.
type stepSpan struct {
	Text     string
	Kind     app.SQLKind
	Var      int    // plan.NoVar for text
	Color    int    // the chip's colour index (first appearance in the plan)
	Tip      string // a chip's variable, or a number's decoded value
	Selected bool
	// Call marks a use of the call picked in the graph.
	Call bool
}

// stepSpans lays out a step body in a form (Names or $n), substeps one
// per line, with selVar's chips marked (plan.NoVar: none) and the uses of
// call ("": none) marked: function names that read as call, and chips
// whose name starts with it. The spans' texts concatenate to the body's
// text in that form; the cut note, if any, ends it on its own line.
func stepSpans(b *app.StepBody, names bool, selVar int, call string) []stepSpan {
	var out []stepSpan

	for i, line := range b.Lines(names) {
		if i > 0 {
			out = append(out, stepSpan{Text: "\n", Var: plan.NoVar})
		}

		for _, s := range line {
			sp := stepSpan{Text: s.Text, Kind: s.Kind, Var: s.Var, Call: callUse(s, call), Tip: s.Tip}

			if s.Var != plan.NoVar {
				sp.Color = colorIndex(b.Order, s.Var)
				sp.Selected = s.Var == selVar

				tip := b.Tips[s.Var]
				if names {
					sp.Tip = tip.Names
				} else {
					sp.Tip = tip.Raw
				}

				if s.Tip != "" { // the numbers the chip's label hides
					sp.Tip += "\n" + s.Tip
				}
			}

			out = append(out, sp)
		}
	}

	if b.Cut != "" {
		out = append(out, stepSpan{Text: "\n" + b.Cut, Kind: app.SQLComment, Var: plan.NoVar})
	}

	return out
}

// callUse reports whether s uses call: a function name that reads as it
// (SUM_OF_COUNTS reads as COUNT) or a chip named "call(…)".
func callUse(s app.StepSeg, call string) bool {
	switch {
	case call == "":
		return false
	case s.Var != plan.NoVar:
		return strings.HasPrefix(s.Text, call+"(")
	case s.Kind == app.SQLFunction:
		return plan.QueryName(s.Text) == call
	}

	return false
}

// callMarkAlpha is the accent's opacity in the mark behind a picked
// call's uses.
const callMarkAlpha = 0.35

// markInk is the opaque mark behind a picked call's use (the accent at
// callMarkAlpha over base) and its text: text moved only as far as it
// takes to reach WCAG AA on the mark.
func markInk(base, accent, text colorscale.RGB) (fg, bg colorscale.RGB) {
	bg = colorscale.Over(accent, callMarkAlpha, base)

	return colorscale.Readable(text, 1, bg, colorscale.MaxTextContrast), bg
}

// colorIndex is variable v's colour index: its first appearance in the
// plan, or its number when the order's scan did not reach it.
func colorIndex(order map[int]int, v int) int {
	if i, ok := order[v]; ok {
		return i
	}

	return v
}

// varLink is the link of variable v's chips; parseVarLink reads it back.
func varLink(v int) string { return "var:" + strconv.Itoa(v) }

func parseVarLink(link string) (int, bool) {
	if len(link) < 5 || link[:4] != "var:" {
		return plan.NoVar, false
	}

	v, err := strconv.Atoi(link[4:])
	if err != nil || v < 0 {
		return plan.NoVar, false
	}

	return v, true
}

// Variable chip colours: one hue per colour index, golden-angle spaced,
// as a tint behind coloured text. varHues bounds the distinct hues (the
// palette cache's size); past it hues repeat.
const (
	varHues        = 48
	goldenAngle    = 137.50776405003785
	varTint        = 0.16 // tint over the background, light appearance
	varTintDark    = 0.28
	varTintSel     = 0.42 // a selected variable's tint
	varTintSelDark = 0.55
)

// varInk is a chip's text and background colours for colour index k
// over background base: the text reaches WCAG AA (4.5) on the tint.
func varInk(base colorscale.RGB, dark bool, k int, selected bool) (fg, bg colorscale.RGB) {
	hue := math.Mod(float64(((k%varHues)+varHues)%varHues)*goldenAngle, 360)
	pure := hsl(hue, 0.7, 0.5)

	tint := varTint
	if dark {
		tint = varTintDark
	}

	if selected {
		tint = varTintSel
		if dark {
			tint = varTintSelDark
		}
	}

	bg = colorscale.Mix(base, pure, tint)

	text := hsl(hue, 0.75, 0.32)
	if dark {
		text = hsl(hue, 0.8, 0.75)
	}

	return colorscale.Readable(text, 1, bg, colorscale.MaxTextContrast), bg
}

// hsl converts hue (degrees), saturation and lightness to sRGB.
func hsl(h, s, l float64) colorscale.RGB {
	c := (1 - math.Abs(2*l-1)) * s
	hp := h / 60
	x := c * (1 - math.Abs(math.Mod(hp, 2)-1))

	var r, g, b float64

	switch {
	case hp < 1:
		r, g = c, x
	case hp < 2:
		r, g = x, c
	case hp < 3:
		g, b = c, x
	case hp < 4:
		g, b = x, c
	case hp < 5:
		r, b = x, c
	default:
		r, b = c, x
	}

	m := l - c/2

	return colorscale.RGB{R: r + m, G: g + m, B: b + m}
}
