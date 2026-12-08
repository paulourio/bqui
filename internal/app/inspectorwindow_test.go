package app

import (
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

func TestCanOpenInspectorWindow(t *testing.T) {
	cases := []struct {
		name   string
		info   ObjectInfo
		hasJob bool
		want   bool
	}{
		{"table", ObjectInfo{Kind: KindTable, Project: "p", Dataset: "d", Name: "t"}, false, true},
		{"view", ObjectInfo{Kind: KindView, Project: "p", Dataset: "d", Name: "v"}, false, true},
		{"materialized view", ObjectInfo{Kind: KindMaterializedView, Project: "p", Dataset: "d", Name: "mv"}, false, true},
		{"external table", ObjectInfo{Kind: KindExternalTable, Project: "p", Dataset: "d", Name: "ext"}, false, true},
		{"snapshot", ObjectInfo{Kind: KindSnapshot, Project: "p", Dataset: "d", Name: "snap"}, false, true},
		{"shard group", ObjectInfo{Kind: KindShardGroup, Project: "p", Dataset: "d", Name: "events_"}, false, true},
		{"routine", ObjectInfo{Kind: KindRoutine, Project: "p", Dataset: "d", Name: "fn"}, false, true},
		{"model", ObjectInfo{Kind: KindModel, Project: "p", Dataset: "d", Name: "m"}, false, true},
		{"dataset", ObjectInfo{Kind: KindDataset, Project: "p", Dataset: "d"}, false, true},
		{"job placeholder", ObjectInfo{Kind: KindPlaceholder, Project: "p", Name: "job_1"}, true, true},
		{"project", ObjectInfo{Kind: KindProject, Project: "p"}, false, false},
		{"row or stage placeholder", ObjectInfo{Kind: KindPlaceholder, Name: "Row 1"}, false, false},
		{"empty", ObjectInfo{}, false, false},
		{"root", ObjectInfo{Kind: KindRoot}, false, false},
		{"section", ObjectInfo{Kind: KindSection}, false, false},
	}

	for _, c := range cases {
		if got := CanOpenInspectorWindow(c.info, c.hasJob); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestInspectorWindowTitle(t *testing.T) {
	cases := []struct {
		name string
		info ObjectInfo
		job  *bq.JobRef
		want string
	}{
		{
			"table",
			ObjectInfo{Kind: KindTable, Project: "proj", Dataset: "sales", Name: "orders"},
			nil,
			"Inspector — orders (proj.sales)",
		},
		{
			"dataset",
			ObjectInfo{Kind: KindDataset, Project: "proj", Dataset: "sales"},
			nil,
			"Inspector — sales (proj)",
		},
		{
			"job with project",
			ObjectInfo{Kind: KindPlaceholder},
			&bq.JobRef{Project: "proj", JobID: "bquxjob_123", Location: "US"},
			"Inspector — bquxjob_123 (proj)",
		},
		{
			"job without project",
			ObjectInfo{Kind: KindPlaceholder},
			&bq.JobRef{JobID: "bquxjob_123"},
			"Inspector — bquxjob_123",
		},
		{
			"unnamed table",
			ObjectInfo{Kind: KindTable},
			nil,
			"Inspector — Object",
		},
	}

	for _, c := range cases {
		if got := InspectorWindowTitle(c.info, c.job); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestInspectorWindowRoles(t *testing.T) {
	for _, c := range Commands {
		if _, ok := inspectorWindowRoles[c.ID]; !ok {
			t.Errorf("command %s has no inspector-window role", c.ID)
		}
	}

	if len(inspectorWindowRoles) != len(Commands)+1 { // + MenuExportResults
		t.Errorf("%d roles for %d commands and one submenu", len(inspectorWindowRoles), len(Commands))
	}

	want := map[string]CommandRole{
		"bqui.run":                 RoleNone,
		"bqui.save":                RoleNone,
		"bqui.newQuery":            RoleNone,
		MenuExportResults:          RoleNone,
		"bqui.zoomIn":              RoleInspector,
		"bqui.zoomOut":             RoleInspector,
		"bqui.actualSize":          RoleInspector,
		"bqui.inspectorSchema":     RoleInspector,
		"bqui.inspectorDetails":    RoleInspector,
		"bqui.inspectorPreview":    RoleInspector,
		"bqui.inspectorOpenWindow": RoleInspector,
		"bqui.settings":            RoleApp,
		"bqui.newWindow":           RoleApp,
		"bqui.unknown":             RoleNone,
	}

	for id, role := range want {
		if got := InspectorWindowRole(id); got != role {
			t.Errorf("%s: role %d, want %d", id, got, role)
		}
	}
}
