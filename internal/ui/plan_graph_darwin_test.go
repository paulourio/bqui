//go:build darwin

package ui

import (
	"strings"
	"testing"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// flaggedPlan has a hot stage flagged "% of slot time", an idle stage
// flagged for compute skew and an unflagged stage reading both.
func flaggedPlan(t *testing.T) *plan.Plan {
	t.Helper()

	pl := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{
			{Id: 0, Name: "S00: Input", SlotMs: 9000, RecordsWritten: 100},
			{Id: 1, Name: "S01: Input", SlotMs: 30, ComputeMsAvg: 100, ComputeMsMax: 1000, RecordsWritten: 10},
			{Id: 2, Name: "S02: Output", SlotMs: 5, InputStages: []int64{0, 1}, RecordsWritten: 1},
		},
	}}})

	if pl == nil {
		t.Fatal("no plan")
	}

	flags := map[int64]string{}
	for _, st := range pl.Stages {
		flags[st.ID] = strings.Join(pl.Flags(st), "; ")
	}

	if !strings.Contains(flags[0], "% of slot time") || !strings.Contains(flags[1], "compute skew") || flags[2] != "" {
		t.Fatalf("fixture flags %v", flags)
	}

	return pl
}

// TestGraphInksBothAppearances checks, in light and in dark, that the
// node colours resolve for the view's appearance and that the flag and
// title of every flagged stage read at 4.5:1 or more on the fill.
func TestGraphInksBothAppearances(t *testing.T) {
	pl := flaggedPlan(t)

	onMain(t, func() {
		g := newGraphPane(nil, nil, nil)
		keepView(g.View)
		g.SetPlan(pl)

		for _, look := range []struct {
			name string
			dark bool
		}{{appearanceAqua, false}, {appearanceDarkAqua, true}} {
			objc.Msg(g.View, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String(look.name)))

			appkit.DrawAs(g.Canvas, func() {
				r, gr, b, _, ok := appkit.ResolveRGBA(appkit.SystemColor("controlBackgroundColor"))
				if !ok {
					t.Fatalf("%s: controlBackgroundColor does not resolve", look.name)
				}

				if lum := (r + gr + b) / 3; (lum < 0.5) != look.dark {
					t.Errorf("%s: base resolves to %.2f %.2f %.2f", look.name, r, gr, b)
				}

				for _, st := range pl.Stages {
					if len(pl.Flags(st)) == 0 {
						continue
					}

					fill, title, flag, ok := g.NodeInks(st.ID)
					if !ok {
						t.Fatalf("%s: no inks for stage %d", look.name, st.ID)
					}

					if c := colorscale.Contrast(flag, 1, fill); c < graphTextContrast-1e-9 {
						t.Errorf("%s stage %d: flag contrast %.2f", look.name, st.ID, c)
					}

					if c := colorscale.Contrast(title, 1, fill); c < graphTextContrast-1e-9 {
						t.Errorf("%s stage %d: title contrast %.2f", look.name, st.ID, c)
					}
				}
			})
		}
	})
}
