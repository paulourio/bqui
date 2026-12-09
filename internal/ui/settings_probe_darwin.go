//go:build darwin

package ui

import (
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/settings"
)

// The methods below let the smoke test drive the Settings window through
// the same paths as its controls.

// SettingsSelectTab selects the User (0), Library (1) or Workbook (2) tab.
func (s *Shell) SettingsSelectTab(i int) {
	if s.prefs != nil {
		s.prefs.tabs.Select(i)
		s.prefs.selectTab(i)
	}
}

// SettingsSearch types a search into the search field.
func (s *Shell) SettingsSearch(query string) {
	if s.prefs != nil {
		objc.Msg(s.prefs.search, "setStringValue:", objc.String(query))
		s.prefs.filter(query)
	}
}

// SettingsVisibleRows lists the setting paths the list shows.
func (s *Shell) SettingsVisibleRows() []string {
	if s.prefs == nil || s.prefs.pane == nil {
		return nil
	}

	var out []string

	for _, it := range s.prefs.pane.items {
		if it.path != "" {
			out = append(out, it.path)
		}
	}

	return out
}

// SettingsControl returns the control of a setting's row.
func (s *Shell) SettingsControl(path string) objc.ID {
	if s.prefs == nil || s.prefs.pane == nil {
		return objc.Nil
	}

	if r := s.prefs.rowFor(s.prefs.pane, path); r != nil {
		return r.control
	}

	return objc.Nil
}

// SettingsRowView is a setting's row in the shown tab, made if needed.
func (s *Shell) SettingsRowView(path string) objc.ID {
	if s.prefs == nil || s.prefs.pane == nil {
		return objc.Nil
	}

	if r := s.prefs.rowFor(s.prefs.pane, path); r != nil {
		return r.view
	}

	return objc.Nil
}

// SettingsRow returns a row as the current tab's model has it, and the text
// its marker and error labels show.
func (s *Shell) SettingsRow(path string) (row settings.Row, marker, errText string) {
	if s.prefs == nil || s.prefs.view == nil || s.prefs.pane == nil {
		return row, "", ""
	}

	for _, r := range s.prefs.view.Rows {
		if r.Path == path {
			row = r
		}
	}

	if r := s.prefs.rowFor(s.prefs.pane, path); r != nil {
		marker = objc.GoString(objc.Msg(r.marker, "stringValue"))

		if !objc.Send[bool](r.error, "isHidden") {
			errText = objc.GoString(objc.Msg(r.error, "stringValue"))
		}
	}

	return row, marker, errText
}

// SettingsCommitText enters text in a row's text field, as Return does.
func (s *Shell) SettingsCommitText(path, text string) {
	if s.prefs == nil || s.prefs.pane == nil {
		return
	}

	if r := s.prefs.rowFor(s.prefs.pane, path); r != nil {
		objc.Msg(r.control, "setStringValue:", objc.String(text))
		s.prefs.commitText(r, text)
	}
}

// SettingsView is the current tab's model.
func (s *Shell) SettingsView() *settings.View {
	if s.prefs == nil {
		return nil
	}

	return s.prefs.view
}

// SettingsShowTOML switches to the TOML view, as its segment does.
func (s *Shell) SettingsShowTOML(on bool) {
	if s.prefs == nil {
		return
	}

	mode := settingsModeList
	if on {
		mode = settingsModeTOML
	}

	s.prefs.modes.Select(mode)
	s.prefs.selectMode(mode)
}

// SettingsWebProcessID is the pid of the WebKit process that renders the
// TOML view, or 0 while the view has no page.
func (s *Shell) SettingsWebProcessID() int {
	if s.prefs == nil {
		return 0
	}

	return s.prefs.web.ProcessID()
}

// SettingsPage is the TOML view's page while it exists, and runs js in it.
func (s *Shell) SettingsPage() (*editor.SettingsPage, func(js string)) {
	if s.prefs == nil || s.prefs.web == nil {
		return nil, nil
	}

	return s.prefs.page, s.prefs.web.Eval
}

// SettingsSetConfirm replaces the window's question prompt; nil restores
// the alert.
func (s *Shell) SettingsSetConfirm(fn func(message, info string, buttons ...string) int) {
	if s.prefs == nil {
		return
	}

	if fn == nil {
		fn = appkit.Confirm
	}

	s.prefs.confirm = fn
}

// SettingsBuilt reports whether the shown tab's list exists.
func (s *Shell) SettingsBuilt() bool {
	return s.prefs != nil && s.prefs.pane != nil
}

// SettingsSelectWorkbook picks a folder in the Workbook tab's menu by relative
// path or basename, as a click does.
func (s *Shell) SettingsSelectWorkbook(name string) bool {
	if s.prefs == nil {
		return false
	}

	var root string
	if lib := s.prefs.shell().Workspace.Library(); lib != nil {
		root = lib.Root
	}

	for i, dir := range s.prefs.workbooks {
		rel := ""
		if root != "" {
			if r, err := filepath.Rel(root, dir); err == nil && !strings.HasPrefix(r, "..") {
				rel = filepath.ToSlash(r)
			}
		}

		if rel == name || filepath.Base(dir) == name {
			appkit.SelectPopUp(s.prefs.workbook, i)
			s.prefs.wbIndex = i
			s.prefs.selectTab(int(settings.LevelWorkbook))

			return true
		}
	}

	return false
}

// SettingsScrollY is how far the shown tab's list is scrolled.
func (s *Shell) SettingsScrollY() float64 {
	if s.prefs == nil || s.prefs.pane == nil {
		return 0
	}

	return appkit.ViewBounds(objc.Msg(s.prefs.pane.list.Scroll, "contentView")).Origin.Y
}

// SettingsBannerLink is the banner's i-th link button.
func (s *Shell) SettingsBannerLink(i int) objc.ID {
	if s.prefs == nil {
		return objc.Nil
	}

	return s.prefs.banner.LinkButton(i)
}

// SettingsBanner is the window's banner text, "" when hidden.
func (s *Shell) SettingsBanner() string {
	if s.prefs == nil || !s.prefs.banner.Visible() {
		return ""
	}

	title, detail, _ := s.prefs.banner.Text()

	return title + ": " + detail
}

// SettingsStatus is the line after the search field, "" when hidden.
func (s *Shell) SettingsStatus() string {
	if s.prefs == nil || s.prefs.status == objc.Nil || objc.Send[bool](s.prefs.status, "isHidden") {
		return ""
	}

	return appkit.StringValue(s.prefs.status)
}

// SettingsListScroll is the shown tab's list scroll view (objc.Nil if none).
func (s *Shell) SettingsListScroll() objc.ID {
	if s.prefs == nil || s.prefs.pane == nil {
		return objc.Nil
	}

	return s.prefs.pane.list.Scroll
}

// SettingsScrollTo scrolls the shown tab's list to an offset (smoke checks).
func (s *Shell) SettingsScrollTo(y float64) {
	if s.prefs != nil && s.prefs.pane != nil {
		s.prefs.pane.list.ScrollTo(y)
	}
}

// SettingsSection is the sidebar section the shown tab's list shows ("" when
// none).
func (s *Shell) SettingsSection() string {
	if s.prefs == nil || s.prefs.pane == nil {
		return ""
	}

	return s.prefs.pane.current
}

// SettingsRowState is a check box row's read-only text ("On" or "Off") and
// whether its box is hidden in its place.
func (s *Shell) SettingsRowState(path string) (text string, boxHidden bool) {
	if s.prefs == nil || s.prefs.pane == nil {
		return "", false
	}

	r := s.prefs.rowFor(s.prefs.pane, path)
	if r == nil || r.state == objc.Nil {
		return "", false
	}

	return appkit.StringValue(r.state), objc.Send[bool](r.control, "isHidden")
}

// SettingsDescription is a setting's description as shown, and its link's
// title ("" when the description is short).
func (s *Shell) SettingsDescription(path string) (text, link string) {
	if s.prefs == nil || s.prefs.pane == nil {
		return "", ""
	}

	r := s.prefs.rowFor(s.prefs.pane, path)
	if r == nil {
		return "", ""
	}

	text = appkit.StringValue(r.desc)
	if r.more != objc.Nil {
		link = objc.GoString(objc.Msg(r.more, "title"))
	}

	return text, link
}
