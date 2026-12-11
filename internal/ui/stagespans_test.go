package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/plan"
)

func TestStepSpans(t *testing.T) {
	t.Parallel()

	b := &app.StepBody{
		Raw: [][]app.StepSeg{
			{{Text: "$1", Var: 1}, {Text: ":word, ", Var: plan.NoVar}, {Text: "$2", Var: 2}},
			{{Text: "FROM", Kind: app.SQLKeyword, Var: plan.NoVar}, {Text: " t", Var: plan.NoVar}},
		},
		Names: [][]app.StepSeg{
			{{Text: "word", Var: 1}, {Text: ", ", Var: plan.NoVar}, {Text: "$2", Var: 2}},
			{{Text: "FROM", Kind: app.SQLKeyword, Var: plan.NoVar}, {Text: " t", Var: plan.NoVar}},
		},
		Tips:  map[int]app.VarTip{1: {Names: "n1", Raw: "r1"}},
		Order: map[int]int{1: 0},
		Cut:   "3 more substeps not shown",
	}

	join := func(ss []stepSpan) string {
		var sb strings.Builder
		for _, s := range ss {
			sb.WriteString(s.Text)
		}

		return sb.String()
	}

	raw := stepSpans(b, false, 2, "")
	if got := join(raw); got != "$1:word, $2\nFROM t\n3 more substeps not shown" {
		t.Errorf("raw text %q", got)
	}

	names := stepSpans(b, true, plan.NoVar, "")
	if got := join(names); got != "word, $2\nFROM t\n3 more substeps not shown" {
		t.Errorf("names text %q", got)
	}

	if raw[0].Tip != "r1" || names[0].Tip != "n1" || raw[0].Color != 0 || raw[2].Color != 2 {
		t.Errorf("chip 1: raw %+v names %+v; chip 2 %+v", raw[0], names[0], raw[2])
	}

	if raw[0].Selected || !raw[2].Selected || names[2].Selected {
		t.Error("selection marks the wrong chips")
	}
}

func TestVarLink(t *testing.T) {
	t.Parallel()

	if v, ok := parseVarLink(varLink(302)); !ok || v != 302 {
		t.Errorf("round trip %d %v", v, ok)
	}

	for _, bad := range []string{"", "var:", "var:x", "var:-1", "http://x"} {
		if _, ok := parseVarLink(bad); ok {
			t.Errorf("parseVarLink(%q) ok", bad)
		}
	}
}

// TestVarInkContrast checks every hue, plain and selected, on both
// appearances' backgrounds: the chip text reaches WCAG AA on its tint,
// and nearby colour indexes get different tints.
func TestVarInkContrast(t *testing.T) {
	t.Parallel()

	for _, dark := range []bool{false, true} {
		base := fallbackGraphPalette(dark).Base

		for k := range varHues + 1 {
			for _, sel := range []bool{false, true} {
				fg, bg := varInk(base, dark, k, sel)
				if c := colorscale.Contrast(fg, 1, bg); c < colorscale.MaxTextContrast-1e-6 {
					t.Errorf("dark %v k %d selected %v: contrast %.2f", dark, k, sel, c)
				}
			}
		}

		_, a := varInk(base, dark, 0, false)
		_, b := varInk(base, dark, 1, false)

		if a == b {
			t.Errorf("dark %v: indexes 0 and 1 share a tint", dark)
		}

		_, w := varInk(base, dark, varHues, false)
		if w != a {
			t.Errorf("dark %v: index %d does not wrap to 0", dark, varHues)
		}
	}
}

func TestStepSpansLiteralTip(t *testing.T) {
	t.Parallel()

	const tip = "DATE 2025-02-04"

	line := func(chip string) []app.StepSeg {
		return []app.StepSeg{
			{Text: "equal(", Kind: app.SQLFunction, Var: plan.NoVar},
			{Text: chip, Var: 1},
			{Text: ", ", Var: plan.NoVar},
			{Text: "20123", Kind: app.SQLNumber, Var: plan.NoVar, Tip: tip},
			{Text: ")", Var: plan.NoVar},
		}
	}
	b := &app.StepBody{
		Raw: [][]app.StepSeg{line("$1")}, Names: [][]app.StepSeg{line("event_date")},
		Tips: map[int]app.VarTip{1: {Names: "n1", Raw: "r1"}},
	}

	for _, names := range []bool{true, false} {
		var text strings.Builder

		tips := map[string]string{}

		for _, s := range stepSpans(b, names, plan.NoVar, "") {
			text.WriteString(s.Text)
			tips[s.Text] = s.Tip
		}

		chip, chipTip := "$1", "r1"
		if names {
			chip, chipTip = "event_date", "n1"
		}

		if want := "equal(" + chip + ", 20123)"; text.String() != want {
			t.Errorf("names=%v: text %q; want %q", names, text.String(), want)
		}

		if tips["20123"] != tip || tips[chip] != chipTip || tips[", "] != "" || tips[")"] != "" {
			t.Errorf("names=%v: tips %q", names, tips)
		}
	}

	// A chip that hides numbers adds them to its variable's tooltip, also
	// when it uses the picked call.
	b.Names = [][]app.StepSeg{{{Text: "COUNTIF(greater(d, 20123))", Var: 1, Tip: "20123 = " + tip}}}
	if got := stepSpans(b, true, plan.NoVar, "COUNTIF")[0].Tip; got != "n1\n20123 = "+tip {
		t.Errorf("collapsed chip tip %q", got)
	}
}
