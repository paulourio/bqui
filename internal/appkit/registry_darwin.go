//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// RegistryStat is the state of one Go registry keyed by Objective-C
// objects: the entries alive and those deleted because their object was
// destroyed (leak checks).
type RegistryStat struct {
	Name     string `json:"name"`
	Live     int    `json:"live"`
	Released int    `json:"released"`
}

// RegistryStats reports every appkit registry and the objc targets.
func RegistryStats() []RegistryStat {
	return []RegistryStat{
		{"targets", objc.TargetCount(), objc.TargetsReleased()},
		stat("commands", &commands),
		stat("outlines", &outlines),
		stat("outlineViews", &outlineViews),
		stat("tables", &tables),
		stat("tableByView", &tableByView),
		stat("tableHeaders", &tableHeaders),
		stat("rowSeparators", &rowSeparators),
		stat("rowRecords", &rowRecords),
		stat("cellFills", &cellFills),
		stat("pillCells", &pillCells),
		stat("canvases", &canvases),
		stat("canvasFocusable", &canvasFocusable),
		stat("toolbars", &toolbars),
		stat("keyHandlers", &keyHandlers),
		stat("keyDownFilters", &keyDownFilters),
		stat("hintOverlays", &hintOverlays),
		stat("searchKeyHandlers", &searchKeyHandlers),
		stat("firstResponderHooks", &firstResponderHooks),
		stat("windowDelegates", &windowDelegates),
		stat("popoverDelegates", &popoverDelegates),
		stat("popUps", &popUps),
		stat("popUpMenus", &popUpMenus),
		stat("viewLists", &viewLists),
		stat("bodyDelegates", &bodyDelegates),
		stat("boxOverlays", &boxOverlays),
		stat("textScrollViews", &textScrollViews),
		stat("textFieldEntries", &textFieldEntries),
		stat("appDelegates", &appDelegates),
		stat("tintBoxes", &tintBoxes),
	}
}

func stat[T any](name string, r *objc.Registry[T]) RegistryStat {
	return RegistryStat{Name: name, Live: r.Len(), Released: r.Released()}
}

// CommandCount is how many command targets are alive (leak checks).
func CommandCount() int { return commands.Len() }
