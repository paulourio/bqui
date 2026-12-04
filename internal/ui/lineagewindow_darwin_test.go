//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// The tab's button opens one lineage window; pressing it again keeps
// one; switching lineage off closes it, and so does closing the editor
// window.
func TestLineageWindow(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		s.SelectTab(TabResults) // a new shell opens on Lineage: hide the tab
		s.OpenLineageWindow()
		first := s.LineageWindowID()

		if first == objc.Nil || !s.lineage.visWin || s.LineagePipeline().Request() == nil {
			t.Fatalf("no window (%v) or no request", first)
		}

		s.OpenLineageWindow()

		if s.LineageWindowID() != first {
			t.Error("a second press opened another window")
		}

		if req := s.LineagePipeline().Request(); req.Win == nil || req.Tab != nil {
			t.Errorf("request with the tab hidden: tab %v, window %v", req.Tab != nil, req.Win != nil)
		}

		s.lineageOn = false
		s.setLineageTab(false)

		if s.LineageWindowID() != objc.Nil || s.LineagePipeline().Request() != nil {
			t.Error("switching lineage off left the window or the request")
		}

		s.lineageOn = true
		s.setLineageTab(true)
		s.OpenLineageWindow()

		if s.LineageWindowID() == objc.Nil {
			t.Fatal("no window after switching lineage on")
		}

		s.Close()

		if s.LineageWindowID() != objc.Nil {
			t.Error("closing the editor window left the lineage window")
		}
	})
}
