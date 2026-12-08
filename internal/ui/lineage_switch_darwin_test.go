//go:build darwin

package ui

import (
	"context"
	"testing"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// Switching lineage off removes the segment and hides the menu item,
// drops the request and parses nothing more; switching it on brings the
// segment back after Chart and keeps the selected tab by ID.
func TestLineageSwitch(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.ShowBottomTab(TabLineage) })
	applyLineage(t, s, lineageTestSQL)

	onMain(t, func() {
		s.lineageOn = false
		s.setLineageTab(false)
		s.RebuildMenus()

		if n := s.Tabs().SegmentCount(); n != 8 || s.SelectedTab() != TabResults {
			t.Errorf("off: %d segments, tab %d", n, s.SelectedTab())
		}

		if st, ok := appkit.MenuItemByID(s.NSApp, "bqui.showLineage"); ok && st.Enabled {
			t.Errorf("off: View › Lineage enabled: %+v", st)
		}

		if s.CommandEnabled("bqui.showLineage") {
			t.Error("off: bqui.showLineage runs")
		}

		if s.LineagePipeline().Request() != nil || s.LineageRetained() || s.lineage.tabViews.Len() != 0 {
			t.Error("off: lineage kept its request, a scene, a layout or its views")
		}

		// Off, the tab's pane is not built at all.
		if s.Lineage() != nil || len(objc.ArrayItems(objc.Msg(s.lineage.host, "subviews"))) != 0 {
			t.Error("off: the Lineage pane still exists")
		}

		s.ShowBottomTab(TabLineage) // inert: Results stays

		if s.SelectedTab() != TabResults {
			t.Errorf("off: showLineage selected tab %d", s.SelectedTab())
		}
	})

	before := s.LineagePipeline().Parsed()
	if res := s.LineagePipeline().Run(context.Background(), []lsp.StatementInfo{{Text: "SELECT id FROM x.y;"}}); res != nil || s.LineagePipeline().Parsed() != before {
		t.Errorf("off: a fetch built lineage (%v), parsed %d more", res != nil, s.LineagePipeline().Parsed()-before)
	}

	onMain(t, func() {
		s.SelectTab(TabGraph) // disabled without a job: Results
		s.SelectTab(TabJSON)
		s.lineageOn = true
		s.setLineageTab(true)

		if s.Lineage() == nil {
			t.Fatal("on: no Lineage pane")
		}

		if n := s.Tabs().SegmentCount(); n != 9 || s.SelectedTab() != TabJSON || s.Tabs().SegmentLabel(3) != "Lineage" {
			t.Errorf("on: %d segments, tab %d, segment 3 %q", n, s.SelectedTab(), s.Tabs().SegmentLabel(3))
		}
	})
}
