//go:build darwin

package ui

import (
	"math"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/theme"
)

// The chart's text and the rows that hold it follow the interface size
// when the chart restyles (as ApplyTheme makes it after a size change),
// and come back exactly.
func TestChartFollowsUISize(t *testing.T) {
	s := newChartShell(t)
	p := s.Chart

	onMain(t, func() {
		t.Cleanup(func() {
			onMain(t, func() {
				appkit.SetUIFontSize(theme.DefaultUIFontSize)
				p.restyle()
			})
		})

		near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

		if !near(p.FontSize(), chartFontSize) || p.look.legendH() != chartLegendRow || p.look.hoverH() != hoverRow {
			t.Fatalf("default: font %v, legend row %v, hover row %v", p.FontSize(), p.look.legendH(), p.look.hoverH())
		}

		appkit.SetUIFontSize(18)
		p.restyle()

		ratio := 18 / theme.DefaultUIFontSize
		if !near(p.FontSize(), chartFontSize*ratio) {
			t.Errorf("font at 18 pt = %v, want %v", p.FontSize(), chartFontSize*ratio)
		}

		if want := math.Ceil(chartLegendRow * ratio); p.look.legendH() != want {
			t.Errorf("legend row at 18 pt = %v, want %v", p.look.legendH(), want)
		}

		if want := math.Ceil(hoverRow * ratio); p.look.hoverH() != want {
			t.Errorf("hover row at 18 pt = %v, want %v", p.look.hoverH(), want)
		}

		// A hover box too wide for its cap is cut at the cap, which
		// grows with the text.
		long := ChartHover{X: strings.Repeat("W", 200)}
		if w, _ := p.boxSize(long); !near(w, hoverMaxW*ratio) {
			t.Errorf("widest hover box at 18 pt = %v, want %v", w, hoverMaxW*ratio)
		}

		appkit.SetUIFontSize(theme.DefaultUIFontSize)
		p.restyle()

		if !near(p.FontSize(), chartFontSize) || p.look.legendH() != chartLegendRow || p.look.hoverH() != hoverRow {
			t.Errorf("back: font %v, legend row %v, hover row %v", p.FontSize(), p.look.legendH(), p.look.hoverH())
		}

		if w, _ := p.boxSize(long); !near(w, hoverMaxW) {
			t.Errorf("widest hover box back at the default = %v, want %v", w, hoverMaxW)
		}
	})
}
