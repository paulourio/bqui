//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// Node rows at the default interface size, from the node's top: title,
// detail, flag and call pills (plan.NodeHeight leaves room for all).
const (
	graphInset   = 10.0
	graphTitleY  = 7.0
	graphDetailY = 25.0
	graphFlagY   = 39.0
	graphPillY   = 57.0
	graphPillH   = 13.0
	graphPillPad = 4.0 // text inset inside a pill
	graphPillGap = 4.0
)

// fonts are the graph's fonts at the current interface size.
type graphFonts struct{ title, small, pill, label objc.ID }

func newGraphFonts() graphFonts {
	return graphFonts{
		title: appkit.UIFont(graphTitleSize, appkit.WeightSemibold, false),
		small: appkit.UIFont(graphDetailSize, appkit.WeightRegular, true),
		pill:  appkit.UIFont(graphPillSize, appkit.WeightMedium, false),
		label: appkit.UIFont(graphLabelSize, appkit.WeightRegular, false),
	}
}

// layoutPills places each stage node's call pills on its last row, at
// most graphMaxPills and a "+n" pill, fewer when they do not fit the
// node's width.
func (g *GraphPane) layoutPills() []GraphPill {
	if g.plan == nil {
		return nil
	}

	font := newGraphFonts().pill
	k := g.layout.NodeW / plan.NodeWidth

	var out []GraphPill

	for _, st := range g.plan.Stages {
		n, ok := g.layout.Nodes[st.ID]
		if !ok {
			continue
		}

		width := func(t string) float64 { return appkit.FontTextWidth(t, font) + 2*graphPillPad*k }
		x := n.X + graphInset*k

		for _, t := range fitPills(g.calls[st.ID].calls, width, n.W-2*graphInset*k, graphPillGap*k) {
			call := ""
			if !morePill(t) {
				call = t
			}

			w := width(t)
			out = append(out, GraphPill{ID: st.ID, Call: call, Text: t, R: appkit.MakeRect(x, n.Y+graphPillY*k, w, graphPillH*k)})
			x += w + graphPillGap*k
		}
	}

	return out
}

// layoutLabels places the record count of each node with edges leaving
// it, centred in the gap under it, where its edges start.
func (g *GraphPane) layoutLabels() []GraphLabel {
	if g.plan == nil {
		return nil
	}

	var out []GraphLabel

	font := newGraphFonts().label

	for _, n := range g.layout.Nodes {
		if !n.Out {
			continue
		}

		records, estimate := int64(-1), false

		if n.Table >= 0 {
			records, estimate = g.layout.Tables[n.Table].Records, g.layout.Tables[n.Table].Estimate
		} else if st, ok := g.plan.Stage(n.ID); ok {
			records = st.RecordsWritten
		}

		if text := edgeLabel(records, estimate); text != "" {
			gap := plan.VGap * g.layout.NodeW / plan.NodeWidth
			out = append(out, GraphLabel{
				ID: n.ID, Text: text, At: appkit.Point{X: n.X + n.W/2, Y: n.Y + n.H + gap/2},
				W: appkit.FontTextWidth(text, font),
			})
		}
	}

	return out
}

// layoutTableNames cuts each data source's name from the left to fit its
// node, by Layout.Tables index.
func (g *GraphPane) layoutTableNames() []string {
	font := newGraphFonts().title
	k := g.layout.NodeW / plan.NodeWidth
	textW := g.layout.NodeW - 2*graphInset*k
	out := make([]string, len(g.layout.Tables))

	for i, t := range g.layout.Tables {
		out[i] = cutLeft(t.Name, func(s string) bool { return appkit.FontTextWidth(s, font) <= textW })
	}

	return out
}

// Draw implements appkit.CanvasHandler: edges, record counts, data
// sources, then stages with their pills, the selected stage and the
// stages calling the picked call outlined.
func (g *GraphPane) Draw(appkit.Rect) {
	if g.plan == nil {
		return
	}

	edge := appkit.SystemColor("tertiaryLabelColor")
	for _, e := range g.layout.Edges {
		appkit.StrokeCurve(appkit.Point(e.A), appkit.Point(e.B), 1.5, edge)
	}

	fonts := newGraphFonts()
	pal := g.palette()
	k := g.layout.NodeW / plan.NodeWidth

	g.drawLabels(fonts, k)

	for _, n := range g.layout.Nodes {
		if n.Table >= 0 {
			g.drawTable(n, fonts, pal, k)
		}
	}

	for _, st := range g.plan.Stages {
		if n, ok := g.layout.Nodes[st.ID]; ok { // a stage past the node cap has none
			g.drawStage(st, n, fonts, pal, k)
		}
	}

	for _, p := range g.pills {
		in := g.inks.node(pal, p.ID, g.share(p.ID))
		appkit.FillRoundedRect(p.R, p.R.Size.Height/2, ink(in.PillFill))

		if p.Call != "" && p.Call == g.call {
			appkit.StrokeRoundedRect(p.R, p.R.Size.Height/2, 1.5, appkit.SystemColor("controlAccentColor"))
		}

		appkit.DrawTextAligned(p.Text, appkit.MakeRect(p.R.Origin.X, p.R.Origin.Y, p.R.Size.Width, p.R.Size.Height),
			fonts.pill, ink(in.Pill), appkit.AlignCenter)
	}
}

// drawLabels draws the record counts over pills of the view's
// background, so edges do not strike through them.
func (g *GraphPane) drawLabels(fonts graphFonts, k float64) {
	bg := objc.Msg(g.Scroll, "backgroundColor")
	if bg == objc.Nil {
		bg = appkit.SystemColor("windowBackgroundColor")
	}

	text := appkit.SystemColor("secondaryLabelColor")
	h := 14 * k

	for _, l := range g.labels {
		w := l.W + 10*k
		r := appkit.MakeRect(l.At.X-w/2, l.At.Y-h/2, w, h)
		appkit.FillRoundedRect(r, h/2, bg)
		appkit.DrawTextAligned(l.Text, r, fonts.label, text, appkit.AlignCenter)
	}
}

// drawTable draws a data source: the idle fill, a dashed border, the
// table name cut from the left to fit and "Data source".
func (g *GraphPane) drawTable(n *plan.Node, fonts graphFonts, pal graphPalette, k float64) {
	r := appkit.MakeRect(n.X, n.Y, n.W, n.H)
	in := pal.node(0)

	appkit.FillRoundedRect(r, 8*k, ink(in.Fill))
	appkit.StrokeRoundedRectDash(r, 8*k, 1, appkit.SystemColor("secondaryLabelColor"), []float64{4 * k, 3 * k})

	textW := n.W - 2*graphInset*k
	name := g.layout.Tables[n.Table].Name
	if n.Table < len(g.tableNames) {
		name = g.tableNames[n.Table]
	}

	appkit.DrawText(name, appkit.MakeRect(n.X+graphInset*k, n.Y+5*k, textW, 16*k), fonts.title, ink(in.Title))
	appkit.DrawText("Data source", appkit.MakeRect(n.X+graphInset*k, n.Y+22*k, textW, 14*k), fonts.small, ink(in.Detail))
}

// drawStage draws a stage node: its heat fill, border (the accent when
// selected), name, detail line and first flag, and a dashed accent
// outline when it makes the picked call.
func (g *GraphPane) drawStage(st plan.Stage, n *plan.Node, fonts graphFonts, pal graphPalette, k float64) {
	r := appkit.MakeRect(n.X, n.Y, n.W, n.H)
	in := g.inks.node(pal, st.ID, g.share(st.ID))
	accent := appkit.SystemColor("controlAccentColor")

	appkit.FillRoundedRect(r, 8*k, ink(in.Fill))

	width, color := 1.0, appkit.SystemColor("separatorColor")
	if st.ID == g.selected {
		width, color = 2.5, accent
	}

	appkit.StrokeRoundedRect(r, 8*k, width, color)

	if g.calling[st.ID] {
		out := appkit.MakeRect(n.X-4*k, n.Y-4*k, n.W+8*k, n.H+8*k)
		appkit.StrokeRoundedRectDash(out, 11*k, 2, accent, []float64{6 * k, 3 * k})
	}

	inset, textW := graphInset*k, n.W-2*graphInset*k
	appkit.DrawText(st.Name, appkit.MakeRect(n.X+inset, n.Y+graphTitleY*k, textW, 16*k), fonts.title, ink(in.Title))
	appkit.DrawText(nodeDetail(g.metric, st), appkit.MakeRect(n.X+inset, n.Y+graphDetailY*k, textW, 14*k), fonts.small, ink(in.Detail))

	if flags := g.plan.Flags(st); len(flags) > 0 {
		appkit.DrawText("⚠︎ "+flags[0], appkit.MakeRect(n.X+inset, n.Y+graphFlagY*k, textW, 14*k), fonts.small, ink(in.Flag))
	}
}
