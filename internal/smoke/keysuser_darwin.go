//go:build darwin

package smoke

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// smokeKeybindings is a keybindings.json as users write them (comments, a
// trailing comma), with an unknown command and a chord that are skipped.
const smokeKeybindings = `// bqui smoke
[
	{"key": "cmd+shift+t", "command": "bqui.newQuery"},
	{"key": "cmd+t", "command": "-bqui.newQuery"},
	{"key": "cmd+n", "command": "-bqui.newQuery"},
	{"key": "cmd+r", "command": "bqui.run"},
	{"key": "cmd+u", "command": "editor.action.transformToUppercase"},
	{"key": "cmd+e", "command": "bqui.noSuchCommand"},
	{"key": "cmd+k cmd+c", "command": "bqui.run"}, // chords are skipped
]`

// keysUserResult captures a user keybindings.json applied on activation.
type keysUserResult struct {
	Applied          bool
	NewQuery, Run    string
	RunTip           string
	Status           string
	Warning          bool // posted at warning level
	OldKey, NewKey   bool // ⌘T and ⇧⌘T opened a query
	TabBefore, Tab   int  // the content tab around ⌘T (unbound: nothing runs)
	Stray            string
	Upper            string
	Restored         bool
	RestoredNewQuery string
	Err              string
}

// toolbarToolTip reads a main toolbar item's tooltip. Main thread.
func toolbarToolTip(s *ui.Shell, id string) string {
	for _, it := range objc.ArrayItems(objc.Msg(objc.Msg(s.Window, "toolbar"), "items")) {
		if objc.GoString(objc.Msg(it, "itemIdentifier")) == id {
			return objc.GoString(objc.Msg(it, "toolTip"))
		}
	}

	return ""
}

// keysUserFlow writes keybindings.json next to the user's bqlang config,
// reloads the way activation does, presses the rebound keys, and removes
// the file again.
func keysUserFlow(s *ui.Shell) keysUserResult {
	var r keysUserResult

	userConfig := s.Config().UserConfigPath()
	if userConfig == "" {
		r.Err = "no user config path"

		return r
	}

	path := filepath.Join(filepath.Dir(userConfig), "keybindings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		r.Err = err.Error()

		return r
	}

	if err := os.WriteFile(path, []byte(smokeKeybindings), filePerm); err != nil {
		r.Err = err.Error()

		return r
	}

	onMain(s.ApplyUserSettings)

	r.Applied = waitMain(loadTimeout, func() bool { return menuKey(s, "File", "New Query") == "⇧⌘t" })
	onMain(func() {
		r.NewQuery, r.Run = menuKey(s, "File", "New Query"), menuKey(s, "Query", "Run")
		r.RunTip = toolbarToolTip(s, "run")
		// The first warning goes to the status bar; it may have been
		// replaced since, so read the recent messages.
		for _, m := range s.LastMessages() {
			if strings.Contains(m.Text, "bqui.noSuchCommand") {
				r.Status = m.Text
				r.Warning = m.Level == app.StatusWarning
			}
		}
	})

	editor := func() { s.Editor.Focus() }
	onMain(func() { r.TabBefore = s.Tabs().Selected() })
	r.OldKey = keyNewQuery(s, editor, "t", nsCommandKey)
	onMain(func() { r.Tab = s.Tabs().Selected() })
	r.NewKey = keyNewQuery(s, editor, "T", nsCommandKey|nsShiftKey)

	// Let the new query's first reports and tokens land before editing.
	time.Sleep(settleDelay)
	onMain(func() { s.Editor.SetText("select 1") })
	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == "select 1" })
	time.Sleep(settleDelay)
	onMain(func() { s.Editor.Action("editor.action.selectAll") })
	time.Sleep(settleDelay)
	onMain(func() { sendKey(s, "u", nsCommandKey) })
	waitMain(keyWait, func() bool { return s.Workspace.Tab().SQL == "SELECT 1" })
	onMain(func() { r.Upper = s.Workspace.Tab().SQL })

	if err := os.Remove(path); err != nil {
		r.Err = err.Error()
	}

	onMain(s.ApplyUserSettings)

	r.Restored = waitMain(loadTimeout, func() bool { return menuKey(s, "File", "New Query") == "⌘t" })
	onMain(func() {
		r.RestoredNewQuery = menuKey(s, "File", "New Query")
		r.Stray = closeStrayModal(s)
	})

	return r
}

func keysUserChecks(rep *Report, r keysUserResult) {
	rep.check("keys-user-menu", r.Applied && r.NewQuery == "⇧⌘t" && r.Run == "⌘r" && r.RunTip == "Run (⌘R)",
		"New Query %q, Run %q, run tooltip %q %s", r.NewQuery, r.Run, r.RunTip, r.Err)
	rep.check("keys-user-warnings", strings.Contains(r.Status, "bqui.noSuchCommand") && r.Warning,
		"status bar %q (warning level %v)", r.Status, r.Warning)
	rep.check("keys-user-dispatch", !r.OldKey && r.NewKey && r.Tab == r.TabBefore,
		"⌘T opened a query: %v; ⇧⌘T: %v; tab %d → %d after ⌘T", r.OldKey, r.NewKey, r.TabBefore, r.Tab)
	rep.check("keys-user-no-modal", r.Stray == "", "left open after the key presses: %q", r.Stray)
	rep.check("keys-user-editor-rule", r.Upper == "SELECT 1", "after ⌘U (transformToUppercase) %q", r.Upper)
	rep.check("keys-restored", r.Restored, "without the file New Query shows %q", r.RestoredNewQuery)
}
