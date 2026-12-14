package app

import "testing"

// Every app-wide command is a command and runs as usual whichever
// secondary window is key; a window table that tries to reclassify one
// panics when built.
func TestAppWindowRolesSharedByEveryWindow(t *testing.T) {
	if len(appWindowRoles) == 0 {
		t.Fatal("no app-wide commands")
	}

	for id, role := range appWindowRoles {
		if !IsCommand(id) || role != RoleApp {
			t.Errorf("%s: command %v, role %d; want a command with RoleApp", id, IsCommand(id), role)
		}

		if ResultsWindowRole(id) != RoleApp || InspectorWindowRole(id) != RoleApp {
			t.Errorf("%s: results role %d, inspector role %d; want RoleApp in both", id, ResultsWindowRole(id), InspectorWindowRole(id))
		}
	}

	defer func() {
		if recover() == nil {
			t.Error("withAppRoles took a window table that reclassifies bqui.settings")
		}
	}()

	withAppRoles(map[string]CommandRole{"bqui.settings": RoleNone})
}
