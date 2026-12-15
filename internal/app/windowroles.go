package app

import "maps"

// appWindowRoles are the commands that act on the app whichever window is
// key: a results, inspector or editor window. Each secondary window's
// role table adds its own commands to these (withAppRoles).
var appWindowRoles = map[string]CommandRole{
	"bqui.settings":              RoleApp,
	"bqui.openUserConfig":        RoleApp,
	"bqui.openKeybindings":       RoleApp,
	"bqui.newWindow":             RoleApp,
	"bqui.openFolder":            RoleApp,
	"bqui.refreshAllMetadata":    RoleApp,
	"bqui.reindexCatalog":        RoleApp,
	"bqui.help":                  RoleApp,
	"bqui.helpKeyboardShortcuts": RoleApp,
	"bqui.helpVim":               RoleApp,
	"bqui.helpSettings":          RoleApp,
}

// withAppRoles returns a window's role table: own plus appWindowRoles. A
// window cannot reclassify an app-wide command; own naming one is a
// programming error.
func withAppRoles(own map[string]CommandRole) map[string]CommandRole {
	out := make(map[string]CommandRole, len(own)+len(appWindowRoles))
	maps.Copy(out, appWindowRoles)

	for id, role := range own {
		if _, ok := appWindowRoles[id]; ok {
			panic("app: window role table reclassifies app-wide command " + id)
		}

		out[id] = role
	}

	return out
}
