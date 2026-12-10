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

// A click that shows a table in the inspector (explorer, a query's
// tables, Go to Definition) opens a collapsed inspector; a click on a
// project or dataset, which unfolds it, does not.
func TestInspectOpensInspectorForObjects(t *testing.T) {
	s := newReleaseShell(t)

	cases := []struct {
		info app.ObjectInfo
		open bool
	}{
		{app.ObjectInfo{Kind: app.KindProject, Project: app.FakeProject}, false},
		{app.ObjectInfo{Kind: app.KindDataset, Project: app.FakeProject, Dataset: "analytics"}, false},
		{app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "events"}, true},
		{app.ObjectInfo{Kind: app.KindView, Project: app.FakeProject, Dataset: "analytics", Name: "v"}, true},
		{app.ObjectInfo{Kind: app.KindShardGroup, Project: app.FakeProject, Dataset: "analytics", Name: "daily_"}, true},
	}

	for _, c := range cases {
		onMain(t, func() {
			s.setPaneCollapsed(inspectorItem, true)
			s.Inspect(c.info)

			if open := !inspectorCollapsed(s); open != c.open {
				t.Errorf("Inspect(%s %s): inspector open = %v, want %v", c.info.Kind, c.info.FullID(), open, c.open)
			}
		})
	}
}

// Show Schema in the object menu opens the inspector's Schema tab (even
// when collapsed or when another tab was last picked), leaves Results
// untouched, does not start a preview, and preserves wantSeg.
func TestExplorerShowSchemaOpensInspector(t *testing.T) {
	s := newReleaseShell(t)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	runToEnd(t, s, "CREATE TABLE `bqui-demo.analytics.daily_20261201` AS SELECT 1 AS x")
	runToEnd(t, s, "CREATE TABLE `bqui-demo.analytics.daily_20261202` AS SELECT 2 AS x")
	runToEnd(t, s, "SELECT 1 AS x")

	objects := []app.ObjectInfo{
		{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "events"},
		{Kind: app.KindView, Project: app.FakeProject, Dataset: "analytics", Name: "active_users"},
		{
			Kind: app.KindShardGroup, Project: app.FakeProject, Dataset: "analytics", Name: "daily_",
			Shards: []string{"daily_20261202", "daily_20261201"},
		},
	}

	for _, info := range objects {
		var before *app.Run

		onMain(t, func() {
			before = s.Results.Current()
			s.Inspector.wantSeg = segPreview
			s.setPaneCollapsed(inspectorItem, true)
			menuItem(t, s.objectMenu(info, objectMenuOptions{}), "Show Schema").Run()
		})

		waitMain(t, info.Name+"'s schema in the inspector", func() bool {
			return s.Inspector.Current().FullID() == info.FullID() && s.Inspector.SchemaFields() > 0 && s.Inspector.Segment() == segSchema
		})

		onMain(t, func() {
			if got := s.Results.Current(); got != before {
				t.Errorf("%s: Results show %q after Show Schema, want the query", info.Name, got.Snapshot().Title)
			}

			if inspectorCollapsed(s) {
				t.Errorf("%s: inspector still collapsed after Show Schema", info.Name)
			}

			if s.Inspector.PreviewPane().Current() != nil {
				t.Errorf("%s: Show Schema started a preview", info.Name)
			}

			if s.Inspector.wantSeg != segPreview {
				t.Errorf("%s: Show Schema changed wantSeg to %d, want %d", info.Name, s.Inspector.wantSeg, segPreview)
			}
		})

		before = nil
	}
}

// A table opens on Schema even after Details was picked on another
// object: Details stays only with the object it was picked on (a refresh
// keeps it), and a dataset, which has no schema, still shows Details.
func TestInspectorDetailsStaysWithItsObject(t *testing.T) {
	s := newReleaseShell(t)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	events := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "events"}
	users := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"}
	dataset := app.ObjectInfo{Kind: app.KindDataset, Project: app.FakeProject, Dataset: "analytics"}

	loaded := func(info app.ObjectInfo) func() bool {
		return func() bool {
			return s.Inspector.Current().FullID() == info.FullID() && s.Inspector.TableLoaded() && s.Inspector.SchemaFields() > 0
		}
	}

	onMain(t, func() { s.Inspector.Show(events) })
	waitMain(t, "events loaded", loaded(events))
	onMain(t, func() {
		if got := s.Inspector.Segment(); got != segSchema {
			t.Errorf("first table opens on tab %d, want Schema (%d)", got, segSchema)
		}

		s.Inspector.SelectSegment(segDetails)
		s.Inspector.RefreshCurrent()
	})
	waitMain(t, "events refreshed", loaded(events))
	onMain(t, func() {
		if got := s.Inspector.Segment(); got != segDetails {
			t.Errorf("refresh moved Details to tab %d", got)
		}

		s.Inspector.Show(users)
	})
	waitMain(t, "users loaded", loaded(users))
	onMain(t, func() {
		if got := s.Inspector.Segment(); got != segSchema {
			t.Errorf("next table opens on tab %d after Details, want Schema (%d)", got, segSchema)
		}

		if s.Inspector.wantSeg != segSchema {
			t.Errorf("remembered tab %d after leaving Details, want Schema (%d)", s.Inspector.wantSeg, segSchema)
		}

		s.Inspector.Show(dataset)
	})
	waitMain(t, "dataset shown", func() bool {
		return s.Inspector.Current().FullID() == dataset.FullID() && s.Inspector.Segment() == segDetails
	})
}
