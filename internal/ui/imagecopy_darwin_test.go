//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// TestCopyImageNotifyError checks that image copy failures go to
// notifyError (leaving notify uncalled), while successful copies go to
// notify and nil notifyError falls back to notify.
func TestCopyImageNotifyError(t *testing.T) {
	v := objc.Nil

	onMain(t, func() {
		v = appkit.NewView()
		keepView(v)
	})

	var info, errs []string

	reset := func() { info, errs = nil, nil }
	recInfo := func(m string) { info = append(info, m) }
	recErr := func(m string) { errs = append(errs, m) }

	// Empty size -> refused via notifyError only.
	reset()
	onMain(t, func() {
		copyImage(objc.Main, recInfo, recErr, "chart", v, appkit.Size{}, func() {})
	})

	if len(errs) != 1 || !strings.Contains(errs[0], "empty") || len(info) != 0 {
		t.Errorf("empty refusal: info=%q errs=%q", info, errs)
	}

	// Oversized image -> refused via notifyError only.
	reset()
	onMain(t, func() {
		copyImage(objc.Main, recInfo, recErr, "execution graph", v, appkit.Size{Width: 20000, Height: 20000}, func() {})
	})

	if len(errs) != 1 || !strings.Contains(errs[0], "16 megapixels") || len(info) != 0 {
		t.Errorf("oversize refusal: info=%q errs=%q", info, errs)
	}

	// Nil notifyError falls back to notify.
	reset()
	onMain(t, func() {
		copyImage(objc.Main, recInfo, nil, "chart", v, appkit.Size{}, func() {})
	})

	if len(info) != 1 || !strings.Contains(info[0], "empty") {
		t.Errorf("fallback refusal: info=%q", info)
	}

	// Valid image copy -> notify only, notifyError uncalled.
	reset()
	clearPasteboard(t)
	onMain(t, func() {
		copyImage(objc.Main, recInfo, recErr, "chart", v, appkit.Size{Width: 40, Height: 40}, func() {
			appkit.FillRect(appkit.MakeRect(0, 0, 40, 40), appkit.SystemColor("windowBackgroundColor"))
		})
	})
	waitMain(t, "copied image note", func() bool { return len(info) > 0 || len(errs) > 0 })

	if len(info) != 1 || !strings.HasPrefix(info[0], "Copied the chart as an image") || len(errs) != 0 {
		t.Errorf("success: info=%q errs=%q", info, errs)
	}
}

// TestPaneImageCopyUsesNotifyError checks ChartPane, GraphPane,
// LineagePane, and ResultsPane route image copy refusals to NotifyError
// without calling Notify.
func TestPaneImageCopyUsesNotifyError(t *testing.T) {
	t.Run("GraphPane", func(t *testing.T) {
		var info, errs []string

		onMain(t, func() {
			g := newGraphPane(nil, func(m string) { info = append(info, m) }, nil)
			g.NotifyError = func(m string) { errs = append(errs, m) }
			keepView(g.View)
			g.plan = &plan.Plan{}
			g.layout = plan.Layout{Width: 20000, Height: 20000}
			g.CopyImage()
		})

		if len(errs) != 1 || !strings.Contains(errs[0], "16 megapixels") || len(info) != 0 {
			t.Errorf("GraphPane: info=%q errs=%q", info, errs)
		}
	})

	t.Run("ChartPane", func(t *testing.T) {
		var info, errs []string

		onMain(t, func() {
			c := newChartPane(chartHost{
				notify:      func(m string) { info = append(info, m) },
				notifyError: func(m string) { errs = append(errs, m) },
			})
			keepView(c.View)
			c.shown = &chartdata.Chart{HasY: true}
			objc.Msg(c.Canvas, "setFrameSize:", appkit.Size{Width: 20000, Height: 20000})
			c.CopyImage()
		})

		if len(errs) != 1 || !strings.Contains(errs[0], "16 megapixels") || len(info) != 0 {
			t.Errorf("ChartPane: info=%q errs=%q", info, errs)
		}
	})

	t.Run("LineagePane", func(t *testing.T) {
		var info, errs []string

		onMain(t, func() {
			l := &LineagePane{
				Canvas:      appkit.NewView(),
				Scroll:      appkit.NewView(),
				lay:         &dag.Layout{Width: 20000, Height: 20000},
				Notify:      func(m string) { info = append(info, m) },
				NotifyError: func(m string) { errs = append(errs, m) },
			}
			keepView(l.Canvas)
			keepView(l.Scroll)
			l.CopyImage()
		})

		if len(errs) != 1 || !strings.Contains(errs[0], "16 megapixels") || len(info) != 0 {
			t.Errorf("LineagePane: info=%q errs=%q", info, errs)
		}
	})

	t.Run("ResultsPane", func(t *testing.T) {
		var info, errs []string

		onMain(t, func() {
			p := newResultsPane(objc.Main)
			keepView(p.View)
			p.Notify = func(m string) { info = append(info, m) }
			p.NotifyError = func(m string) { errs = append(errs, m) }
			p.copyTableImage()
		})
		waitMain(t, "results image refusal", func() bool { return len(errs) > 0 || len(info) > 0 })

		if len(errs) != 1 || !strings.Contains(errs[0], "empty") || len(info) != 0 {
			t.Errorf("ResultsPane: info=%q errs=%q", info, errs)
		}
	})
}
