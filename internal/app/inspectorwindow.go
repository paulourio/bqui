package app

import (
	"strings"

	"github.com/paulourio/bqui/internal/bq"
)

// CanOpenInspectorWindow reports whether the inspector's current subject
// can open in a separate inspector window: any catalog object the
// inspector describes (dataset, table, view, materialized view, external
// table, snapshot, shard group, routine or model) or a job. Projects,
// result rows, plan stages and empty placeholders return false.
func CanOpenInspectorWindow(info ObjectInfo, hasJob bool) bool {
	if hasJob {
		return true
	}

	switch info.Kind {
	case KindDataset, KindTable, KindView, KindMaterializedView,
		KindExternalTable, KindSnapshot, KindShardGroup,
		KindRoutine, KindModel:
		return true
	case KindRoot, KindSection, KindProject, KindPlaceholder:
	}

	return false
}

// InspectorWindowTitle names a separate inspector window after its object
// or job, with the project/dataset context in parentheses so windows on
// same-named tables in different datasets tell apart.
func InspectorWindowTitle(info ObjectInfo, job *bq.JobRef) string {
	if job != nil {
		id := strings.TrimSpace(job.JobID)
		if id == "" {
			id = "Job"
		}

		if proj := strings.TrimSpace(job.Project); proj != "" {
			return "Inspector — " + id + " (" + proj + ")"
		}

		return "Inspector — " + id
	}

	if info.Kind == KindDataset {
		ds := strings.TrimSpace(info.Dataset)
		if ds == "" {
			ds = "Dataset"
		}

		if proj := strings.TrimSpace(info.Project); proj != "" {
			return "Inspector — " + ds + " (" + proj + ")"
		}

		return "Inspector — " + ds
	}

	name := strings.TrimSpace(info.Name)
	if name == "" {
		name = "Object"
	}

	ctx := joinDot(strings.TrimSpace(info.Project), strings.TrimSpace(info.Dataset))
	if ctx != "" {
		return "Inspector — " + name + " (" + ctx + ")"
	}

	return "Inspector — " + name
}

func joinDot(a, b string) string {
	switch {
	case a != "" && b != "":
		return a + "." + b
	case a != "":
		return a
	default:
		return b
	}
}

// inspectorWindowRoles classifies every command in Commands (and
// MenuExportResults) while a separate inspector window is the key window.
var inspectorWindowRoles = map[string]CommandRole{
	"bqui.settings":              RoleApp,
	"bqui.openUserConfig":        RoleApp,
	"bqui.openKeybindings":       RoleApp,
	"bqui.newWindow":             RoleApp,
	"bqui.openFolder":            RoleApp,
	"bqui.refreshAllMetadata":    RoleApp,
	"bqui.reindexCatalog":        RoleApp,
	"bqui.help":                  RoleApp,
	"bqui.helpKeyboardShortcuts": RoleApp,
	"bqui.helpSettings":          RoleApp,
	"bqui.inspectorSchema":       RoleInspector,
	"bqui.inspectorDetails":      RoleInspector,
	"bqui.inspectorPreview":      RoleInspector,
	"bqui.inspectorPartitions":   RoleInspector,
	"bqui.inspectorOpenWindow":   RoleInspector,
	"bqui.zoomIn":                RoleInspector,
	"bqui.zoomOut":               RoleInspector,
	"bqui.actualSize":            RoleInspector,
	"bqui.resetLayout":           RoleNone,
	"bqui.newQuery":              RoleNone,
	"bqui.open":                  RoleNone,
	"bqui.save":                  RoleNone,
	"bqui.saveAs":                RoleNone,
	"bqui.newWorkbook":           RoleNone,
	"bqui.showWorkbooks":         RoleNone,
	"bqui.openQuery1":            RoleNone,
	"bqui.openQuery2":            RoleNone,
	"bqui.openQuery3":            RoleNone,
	"bqui.openQuery4":            RoleNone,
	"bqui.openQuery5":            RoleNone,
	"bqui.openQuery6":            RoleNone,
	"bqui.openQuery7":            RoleNone,
	"bqui.openQuery8":            RoleNone,
	"bqui.openQuery9":            RoleNone,
	"bqui.insertReference":       RoleNone,
	"bqui.copyReference":         RoleNone,
	"bqui.searchEverywhere":      RoleNone,
	"bqui.showHistory":           RoleNone,
	"bqui.toggleContent":         RoleNone,
	"bqui.showExplorer":          RoleNone,
	"bqui.showResults":           RoleNone,
	"bqui.showJSON":              RoleNone,
	"bqui.showChart":             RoleNone,
	"bqui.showLineage":           RoleNone,
	"bqui.showDiagnostics":       RoleNone,
	"bqui.showExecutionDetails":  RoleNone,
	"bqui.showExecutionGraph":    RoleNone,
	"bqui.showJobInfo":           RoleNone,
	"bqui.run":                   RoleNone,
	"bqui.runStatement":          RoleNone,
	"bqui.stop":                  RoleNone,
	"bqui.compose":               RoleNone,
	"bqui.askGhostText":          RoleNone,
	"bqui.format":                RoleNone,
	"bqui.fixAll":                RoleNone,
	"bqui.goToDefinition":        RoleNone,
	"bqui.showHover":             RoleNone,
	"bqui.toggleSession":         RoleNone,
	"bqui.endSession":            RoleNone,
	MenuExportResults:            RoleNone,
}

// InspectorWindowRole is what command id does while an inspector window is
// the key window; unknown IDs are RoleNone.
func InspectorWindowRole(id string) CommandRole { return inspectorWindowRoles[id] }
