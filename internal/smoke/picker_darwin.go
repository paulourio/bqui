//go:build darwin

package smoke

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

type pickerResult struct{ Opened, Focused, Found, Closed, Activated, Released bool }

// pickerFlow drives the real window shortcut, field target, result table and
// escape key. All controls are resolved in the key window.
func pickerFlow(s *ui.Shell, dir string) pickerResult {
	var result pickerResult
	var panel, field, table, preview objc.ID
	onMain(func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Editor.Focus()
		sendKey(s, "\uf706", nsFunctionKey)
		panel = objc.Msg(s.NSApp, "keyWindow")
		result.Opened = panel != s.Window && objc.GoString(objc.Msg(panel, "title")) == "Search Everywhere"
		if !result.Opened {
			return
		}
		root := objc.Msg(panel, "contentView")
		field = pickerControl(root, "picker-prompt")
		table = pickerControl(root, "picker-results")
		preview = pickerControl(root, "picker-preview")
		result.Focused = field != objc.Nil && objc.Msg(field, "currentEditor") != objc.Nil
		if field != objc.Nil {
			q, ok := s.Workspace.CurrentQuery()
			if ok {
				objc.Msg(field, "setStringValue:", objc.String(q.Name))
			}
			objc.Msg(field, "sendAction:to:", objc.Sel(objc.ActionSelector), objc.Msg(field, "target"))
		}
	})
	if !result.Opened {
		return result
	}
	result.Found = waitMain(loadTimeout, func() bool {
		return table != objc.Nil && objc.Send[int64](table, "numberOfRows") > 0 && objc.GoString(objc.Msg(preview, "string")) != ""
	})
	onMain(func() {
		_ = appkit.WriteWindowPNG(panel, filepath.Join(dir, "picker.png"))
		appkit.SendKey(panel, 53, "\x1b")
	})
	result.Closed = waitMain(loadTimeout, func() bool { return objc.Msg(s.NSApp, "keyWindow") == s.Window && editorFocused(s) })
	if !result.Closed {
		onMain(func() {
			if objc.Msg(s.NSApp, "keyWindow") == panel {
				objc.Msg(panel, "close")
			}
		})
		return result
	}
	result.Activated = pickerOpenQuery(s)
	waitFor(3*time.Second, pickerResourcesReleased)
	result.Released = pickerResourcesReleased()
	return result
}

func pickerOpenQuery(s *ui.Shell) bool {
	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		return false
	}
	const marker = "synthetic_f3_cursor_marker"
	id := store.NewID()
	target, err := s.Workspace.Library().CreateNamedQueryID(q.Workbook, "Picker activation target", id, "SELECT 1;\n-- "+marker+"\nSELECT 2")
	if err != nil {
		return false
	}
	var win, table objc.ID
	onMain(func() {
		sendKey(s, "\uf706", nsFunctionKey)
		win = objc.Msg(s.NSApp, "keyWindow")
		root := objc.Msg(win, "contentView")
		field := pickerControl(root, "picker-prompt")
		table = pickerControl(root, "picker-results")
		if field != objc.Nil {
			appkit.SetString(field, marker)
			objc.Msg(field, "sendAction:to:", objc.Sel(objc.ActionSelector), objc.Msg(field, "target"))
		}
	})
	if win == s.Window {
		return false
	}
	if waitMain(loadTimeout, func() bool {
		return pickerRowTitle(table) == target.Name
	}) {
		onMain(func() { appkit.SendKey(win, 36, "\r") })
	}
	opened := waitMain(loadTimeout, func() bool {
		return objc.Msg(s.NSApp, "keyWindow") == s.Window && s.Workspace.Tab().File == target.Path && s.Workspace.FileID() == id
	})
	if !opened {
		onMain(func() {
			if objc.Msg(s.NSApp, "keyWindow") == win {
				objc.Msg(win, "close")
			}
		})
		return false
	}
	defer onMain(func() { s.OpenLibraryQuery(q.Path) })
	return waitForCursor(s, 2, 4)
}

func waitForCursor(s *ui.Shell, line, column int) bool {
	var found bool
	waitFor(loadTimeout, func() bool {
		raw, err := s.Editor.ProbeKeys(keyProbeTimeout)
		var state struct {
			Line   int `json:"line"`
			Column int `json:"column"`
		}
		found = err == nil && json.Unmarshal(raw, &state) == nil && state.Line == line && state.Column == column
		return found
	})
	return found
}

func pickerRowTitle(table objc.ID) string {
	if table == objc.Nil || objc.Send[int64](table, "numberOfRows") == 0 {
		return ""
	}
	cell := objc.Msg(table, "viewAtColumn:row:makeIfNecessary:", int64(0), int64(0), true)
	value, _, _ := strings.Cut(objc.GoString(objc.Msg(objc.Msg(cell, "textField"), "stringValue")), "    ")
	return value
}

func pickerResourcesReleased() bool {
	for _, reg := range appkit.RegistryStats() {
		if reg.Name == "searchKeyHandlers" && reg.Live != 0 {
			return false
		}
	}
	var stacks bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&stacks, 2)
	text := stacks.String()
	return !strings.Contains(text, "/app/picker.(*Session)") && !strings.Contains(text, ".(*pickerWindow).previewLoop")
}

func pickerControl(view objc.ID, id string) objc.ID {
	if objc.GoString(objc.Msg(view, "identifier")) == id {
		return view
	}
	children := objc.Msg(view, "subviews")
	for i := range objc.Send[uint64](children, "count") {
		if v := pickerControl(objc.Msg(children, "objectAtIndex:", i), id); v != objc.Nil {
			return v
		}
	}
	return objc.Nil
}

func pickerChecks(r *Report, p pickerResult) {
	r.check("picker-keyboard", p.Opened && p.Focused && p.Found && p.Closed, "opened %v, field focused %v, results %v, Esc restored focus %v", p.Opened, p.Focused, p.Found, p.Closed)
	r.check("picker-enter", p.Activated, "Return opened the selected library query: %v", p.Activated)
	r.check("picker-released", p.Released, "picker workers and field delegates released: %v", p.Released)
}
