//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// The explorer's Preview opens the inspector's Preview tab, expanding a
// collapsed inspector, and leaves Results on the query they showed. A
// shard group previews its newest shard there too.
func TestExplorerPreviewOpensInspector(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, "CREATE TABLE `bqui-demo.analytics.daily_20261201` AS SELECT 1 AS x")
	runToEnd(t, s, "CREATE TABLE `bqui-demo.analytics.daily_20261202` AS SELECT 2 AS x")
	runToEnd(t, s, "SELECT 1 AS x")

	objects := []app.ObjectInfo{
		{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "events"},
		{
			Kind: app.KindShardGroup, Project: app.FakeProject, Dataset: "analytics", Name: "daily_",
			Shards: []string{"daily_20261202", "daily_20261201"},
		},
	}

	for _, info := range objects {
		var before *app.Run

		onMain(t, func() {
			before = s.Results.Current()

			s.setPaneCollapsed(inspectorItem, true)
			menuItem(t, s.objectMenu(info, objectMenuOptions{}), "Preview").Run()
		})

		waitMain(t, info.Name+"'s preview in the inspector", func() bool {
			return s.Inspector.Current().FullID() == info.FullID() && s.Inspector.Segment() == segPreview &&
				s.Inspector.PreviewPane().Current() != nil
		})

		onMain(t, func() {
			if got := s.Results.Current(); got != before {
				t.Errorf("%s: Results show %q after Preview, want the query", info.Name, got.Snapshot().Title)
			}

			items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))
			if objc.Send[bool](items[inspectorItem], "isCollapsed") {
				t.Errorf("%s: inspector still collapsed after Preview", info.Name)
			}
		})

		before = nil
	}
}
