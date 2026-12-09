//go:build darwin

package smoke

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// settingsResult captures the Settings window driven through its controls:
// search, a check box, a pop-up and text fields writing the files, the
// source markers, the label editor, the TOML view with its markers, saves,
// unsaved-edit prompts and release, and screenshots of each state.
type settingsResult struct {
	Search      []string   // rows shown for "keyword case"
	Modified    []string   // rows shown for @modified on the User tab
	Sections    []string   // the User tab's sidebar
	ZebraRows   [3][2]bool // results and preview before the click, after it and after Reset
	MinimapFile string     // the user file after clicking the minimap check box
	Minimap     *bool      // Monaco's minimap option after the click
	Workbook    string     // the new workbook file after a pop-up edit
	Formatted   string     // the open query formatted after that edit
	UserMarker  string     // the User tab's keyword_style marker afterwards
	BadValue    string     // the error shown for an invalid value
	BadFile     string     // the workbook file after the invalid value
	ResetFile   string     // the user file after clicking keyword_style's Reset
	Labels      []string   // the user file's labels after Add, edit and Remove
	Scrolled    float64    // the list's scroll offset after the Labels link
	FieldDrift  float64    // how far the list moved when the first field's write landed
	FieldFocus  bool       // the second field had the keyboard after its click
	FieldFile   string     // the user file after the first field's write
	FieldProbe  string     // what the second click found and did
	Status      string     // the status line after the first field's write
	RevealFull  bool       // a field half out of view was fully shown when it took focus
	// SearchScroll is the list's offset before a search, during it, and after it is cleared.
	SearchScroll [3]float64
	LabelsInView bool   // the Labels section's header is fully shown after its link
	DescShort    string // a long description as first shown
	DescFull     string // the same description after Show more
	DescLink     string // the link's title after Show more
	// SectionEditor and SectionLabels are the sidebar sections emphasized after
	// the Editor and Labels links.
	SectionEditor string
	SectionLabels string
	// ReadOnlyState is a read-only check box's text, and whether its box is hidden.
	ReadOnlyState     string
	ReadOnlyBoxHidden bool
	OtherWB           string // the Workbook tab's folder after picking another
	ExternalRow       string // a row's value after another program edited the file
	Unresolved        string // the banner of a workbook below a broken library file
	ReadOnly          string // the banner of the broken library file's tab
	// EnabledReadOnly lists controls left enabled on that read-only tab.
	EnabledReadOnly []string
	Page            settingsProbe
	BadSave         string // the banner after saving an unknown table
	BadSaveFile     string
	Saved           string // the workbook file after a valid save
	SavedProbe      settingsProbe
	Prompts         []string // what the unsaved-edits prompt led to, in order
	Changed         string   // the banner when the file changed under unsaved edits
	Reloaded        string   // the page text after Reload
	CloseKept       bool     // Cancel kept the window open
	TOMLProcess     int      // pid of the TOML view's WebKit process
	EditorProcess   int      // pid of the main editor's WebKit process
	TOMLProcessGone bool     // the TOML view's process ended after closing
	Released        bool     // the window's TOML view is gone after closing
	Shots           []string // screenshots written, or "✕ ..." per failure
	Err             string
}

type settingsProbe struct {
	Text        string `json:"text"`
	Dirty       bool   `json:"dirty"`
	Language    string `json:"language"`
	Markers     int    `json:"markers"`
	HeaderToken string `json:"headerToken"`
	Theme       string `json:"theme"`
	Themed      bool   `json:"themed"`
}

const settingsSQL = "SELECT a FROM t WHERE b = 1"

// Answers of the unsaved-edits prompt (Save, Discard, Cancel).
const (
	answerSave    = 1000
	answerDiscard = 1001
	answerCancel  = 1002
)

func settingsFlow(s *ui.Shell, dir string) settingsResult {
	var r settingsResult

	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open library query"

		return r
	}

	lib := s.Workspace.Library()
	user := filepath.Join(dir, "state", bqconfig.FileName)
	wbFile := bqconfig.FolderConfigPath(filepath.Dir(q.Path))
	libFile := bqconfig.FolderConfigPath(lib.Root)
	other := filepath.Join(lib.Root, "zz-settings-smoke")

	if err := os.WriteFile(user, []byte("# smoke\n[format]\nkeyword_style = \"UPPER_CASE\"\n"), filePerm); err != nil {
		r.Err = err.Error()

		return r
	}

	defer func() {
		_ = os.Remove(user)
		_ = os.RemoveAll(filepath.Dir(wbFile))
		_ = os.RemoveAll(filepath.Dir(libFile))
		_ = os.RemoveAll(other)
		onMain(s.ApplyUserSettings)
	}()

	onMain(s.ShowPreferences)
	settingsTab(s, 0)
	r.shot(s, dir, "settings-user.png")

	onMain(func() {
		s.SettingsSearch("keyword case")
		r.Search = s.SettingsVisibleRows()
		s.SettingsSearch("@modified")
		r.Modified = s.SettingsVisibleRows()
		s.SettingsSearch("")

		for _, title := range []string{"This Mac", "Editor", "Labels", "File"} {
			if visibleView(s, "settings-section-"+title) != objc.Nil {
				r.Sections = append(r.Sections, title)
			}
		}

		const zebraKey = "ui.appearance.zebra_rows"
		rowColors := func() [2]bool {
			return [2]bool{
				objc.Send[bool](s.Results.Table.View, "usesAlternatingRowBackgroundColors"),
				objc.Send[bool](s.Inspector.PreviewPane().Table.View, "usesAlternatingRowBackgroundColors"),
			}
		}

		r.ZebraRows[0] = rowColors()
		if box := s.SettingsControl(zebraKey); box != objc.Nil {
			objc.Msg(box, "performClick:", objc.Nil)
		}

		r.ZebraRows[1] = rowColors()
		rowClick(s, zebraKey, "settings-reset-"+zebraKey)
		r.ZebraRows[2] = rowColors()

		// A click on the real check box writes [ui.editor] minimap.
		if box := s.SettingsControl("ui.editor.minimap"); box != objc.Nil {
			objc.Msg(box, "performClick:", objc.Nil)
		}
	})

	r.MinimapFile = readText(user)

	if raw, err := s.Editor.ProbeOptions(loadTimeout); err == nil {
		var o struct {
			Minimap *bool `json:"minimap"`
		}

		_ = json.Unmarshal(raw, &o)
		r.Minimap = o.Minimap
	}

	settingsEdits(s, &r, user)
	settingsFieldsStay(s, &r, user)
	settingsScrolling(s, &r)
	settingsWorkbook(s, &r, dir, wbFile)
	settingsFiles(s, &r, dir, user, libFile, other)
	settingsTOML(s, &r, dir, wbFile)

	// Closing with unsaved edits asks first; Cancel keeps the window.
	page := newEditorPage(s)
	if page != nil {
		page.setValue("[format]\nindentation = 8\n")
		waitFor(2*time.Second, func() bool { return page.probe().Dirty })
	}

	onMain(func() {
		s.SettingsSetConfirm(func(string, string, ...string) int { return answerCancel })
		objc.Msg(s.PreferencesWindow(), "performClose:", objc.Nil)
		r.CloseKept = objc.Send[bool](s.PreferencesWindow(), "isVisible")
		s.SettingsSetConfirm(func(string, string, ...string) int { return answerDiscard })
		objc.Msg(s.PreferencesWindow(), "performClose:", objc.Nil)
		s.SettingsSetConfirm(nil)
		p, _ := s.SettingsPage()
		r.Released = p == nil && !objc.Send[bool](s.PreferencesWindow(), "isVisible")
	})

	// Other apps on the Mac (other test runs among them) start and end
	// WebContent processes too, so only the TOML view's own one counts.
	waitFor(5*time.Second, func() bool { return processGone(r.TOMLProcess) })
	r.TOMLProcessGone = r.TOMLProcess > 0 && processGone(r.TOMLProcess)

	return r
}

// processGone reports whether no process has pid any more.
func processGone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// settingsTab selects a tab and waits until its rows are built.
func settingsTab(s *ui.Shell, i int) {
	onMain(func() { s.SettingsSelectTab(i) })
	waitMain(loadTimeout, s.SettingsBuilt)
}

// settingsEdits drives the User tab's Reset link, label editor and sidebar.
func settingsEdits(s *ui.Shell, r *settingsResult, user string) {
	onMain(func() {
		rowClick(s, "ui.editor.minimap", "settings-reset-ui.editor.minimap")
		r.ResetFile = readText(user)

		labelSet(s, "settings-label-new-key", "team")
		labelSet(s, "settings-label-new-value", "growth")
		rowClick(s, "labels", "settings-label-add")
		labelSet(s, "settings-label-new-key", "owner")
		labelSet(s, "settings-label-new-value", "pat")
		rowClick(s, "labels", "settings-label-add")

		if f := rowFind(s, "labels", "settings-label-team"); f != objc.Nil {
			objc.Msg(f, "setStringValue:", objc.String("data"))
			objc.Msg(f, "sendAction:to:", objc.Msg(f, "action"), objc.Msg(f, "target"))
		}

		rowClick(s, "labels", "settings-label-remove-owner")
	})

	r.Labels = labelLines(readText(user))

	onMain(func() { clickVisible(s, "settings-section-Labels") })
	time.Sleep(settleDelay)
	onMain(func() { r.Scrolled = s.SettingsScrollY() })
	r.shot(s, filepath.Dir(filepath.Dir(user)), "settings-user-labels.png")
}

// settingsFieldsStay repeats the reported slip: type into a field, scroll to
// another section, click a field there. Leaving the first field writes it,
// and that write must neither move the list nor take the second click.
func settingsFieldsStay(s *ui.Shell, r *settingsResult, user string) {
	const first, second = "ui.editor.tab_size", "settings-label-new-key"

	onMain(func() {
		clickVisible(s, "settings-section-Editor")

		if a := rowFind(s, first, "settings-control-"+first); a != objc.Nil {
			objc.Msg(s.PreferencesWindow(), "makeFirstResponder:", a)
			editor := objc.Msg(a, "currentEditor")
			objc.Msg(editor, "selectAll:", objc.Nil)
			objc.Msg(editor, "insertText:", objc.String("5"))
		}
	})
	time.Sleep(settleDelay)

	onMain(func() { clickVisible(s, "settings-section-Labels") })
	time.Sleep(settleDelay)

	onMain(func() {
		win := s.PreferencesWindow()
		b := rowFind(s, "labels", second)
		before := s.SettingsScrollY()

		accepted := false
		if b != objc.Nil {
			accepted = objc.Send[bool](win, "makeFirstResponder:", b)
		}

		r.FieldDrift = math.Abs(s.SettingsScrollY() - before)
		r.FieldFocus = b != objc.Nil && objc.Msg(win, "firstResponder") == objc.Msg(b, "currentEditor")
		r.Status = s.SettingsStatus()
		r.FieldProbe = fmt.Sprintf("field found %v, accepted %v, key window %v, responder %.120s, field hidden %v, field enabled %v",
			b != objc.Nil, accepted, objc.Send[bool](win, "isKeyWindow"),
			objc.GoString(objc.Msg(objc.Msg(win, "firstResponder"), "description")),
			b != objc.Nil && objc.Send[bool](b, "isHiddenOrHasHiddenAncestor"),
			b != objc.Nil && objc.Send[bool](b, "isEnabled"))
	})
	time.Sleep(settleDelay)

	r.FieldFile = readText(user)
	onMain(func() { rowClick(s, first, "settings-reset-"+first) })
}

// docRect is a view's frame in its list's document coordinates.
func docRect(scroll, v objc.ID) appkit.Rect {
	doc := objc.Msg(scroll, "documentView")

	return objc.Send[appkit.Rect](doc, "convertRect:fromView:", objc.Send[appkit.Rect](v, "bounds"), v)
}

// fullyShown reports whether a view lies wholly inside the list's visible
// part.
func fullyShown(scroll, v objc.ID) bool {
	r := docRect(scroll, v)
	vis := objc.Send[appkit.Rect](scroll, "documentVisibleRect")

	return r.Origin.Y >= vis.Origin.Y-1 && r.Origin.Y+r.Size.Height <= vis.Origin.Y+vis.Size.Height+1
}

// settingsScrolling drives the list's scrolling: a field half out of view
// comes fully into view when it takes focus, a search and its clearing keep
// the scroll position, the Labels link shows its whole section, and a long
// description expands and collapses.
func settingsScrolling(s *ui.Shell, r *settingsResult) {
	const field = "ui.editor.tab_size"

	var a objc.ID

	onMain(func() {
		clickVisible(s, "settings-section-Editor")
		a = rowFind(s, field, "settings-control-"+field)
	})
	time.Sleep(settleDelay)

	onMain(func() { r.SectionEditor = s.SettingsSection() })

	onMain(func() {
		if a != objc.Nil {
			fr := docRect(s.SettingsListScroll(), a)
			s.SettingsScrollTo(fr.Origin.Y + fr.Size.Height/2)
		}
	})
	time.Sleep(settleDelay)

	onMain(func() {
		if a != objc.Nil {
			objc.Msg(s.PreferencesWindow(), "makeFirstResponder:", a)
			r.RevealFull = fullyShown(s.SettingsListScroll(), a)
			objc.Msg(s.PreferencesWindow(), "makeFirstResponder:", objc.Nil)
		}
	})
	time.Sleep(settleDelay)

	onMain(func() {
		r.SearchScroll[0] = s.SettingsScrollY()
		s.SettingsSearch("tab size")
		r.SearchScroll[1] = s.SettingsScrollY()
	})
	time.Sleep(settleDelay)

	onMain(func() {
		s.SettingsSearch("")
		r.SearchScroll[2] = s.SettingsScrollY()
	})

	onMain(func() { clickVisible(s, "settings-section-Labels") })
	time.Sleep(settleDelay)

	onMain(func() {
		if h := visibleView(s, "settings-header-Labels"); h != objc.Nil {
			r.LabelsInView = fullyShown(s.SettingsListScroll(), h)
		}

		r.SectionLabels = s.SettingsSection()
	})

	const long = "ui.results.json_width"

	onMain(func() {
		r.DescShort, _ = s.SettingsDescription(long)
		rowClick(s, long, "settings-more-"+long)
	})
	onMain(func() { r.DescFull, r.DescLink = s.SettingsDescription(long) })
}

// settingsWorkbook drives the Workbook tab: an invalid value, a pop-up
// edit that creates the folder file and reaches bqpls, and the marker it
// puts on the User tab.
func settingsWorkbook(s *ui.Shell, r *settingsResult, dir, wbFile string) {
	settingsTab(s, 2)
	onMain(func() {
		s.SettingsCommitText("format.indentation", "four")
		_, _, r.BadValue = s.SettingsRow("format.indentation")
	})

	if _, err := os.Stat(wbFile); err == nil {
		r.BadFile = "exists"
	}

	onMain(func() {
		ctl := s.SettingsControl("format.keyword_style")
		if ctl == objc.Nil {
			r.Err = "no keyword_style pop-up"

			return
		}

		objc.Msg(ctl, "selectItemWithTitle:", objc.String("LOWER_CASE"))
		objc.Msg(ctl, "sendAction:to:", objc.Msg(ctl, "action"), objc.Msg(ctl, "target"))
	})

	r.Workbook = readText(wbFile)

	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(settingsSQL) })
	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == settingsSQL })
	onMain(s.Editor.Format)
	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL != settingsSQL })
	onMain(func() { r.Formatted = s.Workspace.Tab().SQL })
	r.shot(s, dir, "settings-workbook.png")

	settingsTab(s, 0)
	onMain(func() { _, r.UserMarker, _ = s.SettingsRow("format.keyword_style") })
}

// settingsFiles covers files changed by other programs: a row reloads when
// bqui comes to the front, another workbook from the menu, a broken
// library file (read-only on its tab, unresolved below it), and light mode.
func settingsFiles(s *ui.Shell, r *settingsResult, dir, user, libFile, other string) {
	if err := os.WriteFile(user, []byte("[format]\nindentation = 6\n"), filePerm); err != nil {
		r.Err = err.Error()

		return
	}

	onMain(func() {
		s.ApplyUserSettings() // what coming to the front runs
		row, _, _ := s.SettingsRow("format.indentation")
		r.ExternalRow = formatSetting(row.Value)
	})

	_ = os.MkdirAll(other, 0o750)
	_ = os.MkdirAll(filepath.Dir(libFile), 0o750)
	_ = os.WriteFile(libFile, []byte("[format]\nindentation = \"four\"\n"), filePerm)

	onMain(func() {
		s.ShowPreferences() // relists the workbooks
		s.SettingsSelectWorkbook(filepath.Base(other))
	})
	waitMain(loadTimeout, s.SettingsBuilt)
	onMain(func() {
		if v := s.SettingsView(); v != nil {
			r.OtherWB = v.Tab.Dir
		}

		r.Unresolved = s.SettingsBanner()
	})

	settingsTab(s, 1)
	onMain(func() {
		r.ReadOnly = s.SettingsBanner()

		for _, path := range []string{"format.newline_before_clause", "format.keyword_style", "format.indentation"} {
			if c := s.SettingsControl(path); c != objc.Nil && objc.Send[bool](c, "isEnabled") {
				r.EnabledReadOnly = append(r.EnabledReadOnly, path)
			}
		}

		r.ReadOnlyState, r.ReadOnlyBoxHidden = s.SettingsRowState("format.newline_before_clause")
	})
	r.shot(s, dir, "settings-readonly.png")

	_ = os.Remove(libFile)

	onMain(func() {
		objc.Msg(s.NSApp, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String("NSAppearanceNameAqua")))
	})
	settingsTab(s, 0)
	r.shot(s, dir, "settings-light.png")
	onMain(func() { s.ApplyTheme(s.Theme.Name) }) // restores the theme's appearance
}

// settingsTOML drives the TOML view: the page's state, a refused save, a
// good one, the unsaved-edits prompt on tab switches, and a file changed
// under unsaved edits. It records the WebKit processes of the TOML view
// and of the main editor.
func settingsTOML(s *ui.Shell, r *settingsResult, dir, wbFile string) {
	onMain(func() { s.SettingsSelectWorkbook(filepath.Base(filepath.Dir(filepath.Dir(wbFile)))) })
	settingsTab(s, 2)
	onMain(func() { s.SettingsShowTOML(true) })

	var page *editorPage

	if !waitMain(loadTimeout, func() bool { page = newEditorPage(s); return page != nil && page.ready() }) {
		r.Err = "the TOML page never became ready"

		return
	}

	onMain(func() { r.TOMLProcess, r.EditorProcess = s.SettingsWebProcessID(), s.Editor.WebProcessID() })
	r.Page = page.probe()
	r.shot(s, dir, "settings-toml.png")

	page.setValue("[fromat]\nx = 1\n")
	waitFor(2*time.Second, func() bool { return page.probe().Markers > 0 })
	page.save()
	waitMain(loadTimeout, func() bool { return s.SettingsBanner() != "" })
	onMain(func() { r.BadSave = s.SettingsBanner() })
	r.BadSaveFile = readText(wbFile)

	page.setValue("# from TOML\n[format]\nindentation = 4\n")
	page.save()
	waitFor(loadTimeout, func() bool { return strings.Contains(readText(wbFile), "from TOML") })
	r.Saved = readText(wbFile)
	waitFor(2*time.Second, func() bool { return !page.probe().Dirty })
	r.SavedProbe = page.probe()

	settingsPrompts(s, r, page, wbFile)

	// Another program writes the file under unsaved edits.
	page.setValue("[format]\nindentation = 5\n")
	waitFor(2*time.Second, func() bool { return page.probe().Dirty })
	_ = os.WriteFile(wbFile, []byte("[format]\nindentation = 3\n"), filePerm)
	onMain(func() {
		s.ApplyUserSettings()
		r.Changed = s.SettingsBanner()

		if link := s.SettingsBannerLink(0); link != objc.Nil {
			objc.Msg(link, "performClick:", objc.Nil)
		}
	})
	waitFor(2*time.Second, func() bool { return !page.probe().Dirty })
	r.Reloaded = page.probe().Text
}

// settingsPrompts switches tabs with unsaved TOML edits and answers the
// prompt with Cancel, Discard, then Save.
func settingsPrompts(s *ui.Shell, r *settingsResult, page *editorPage, wbFile string) {
	for _, answer := range []int{answerCancel, answerDiscard, answerSave} {
		// Edits left by the Cancel round are dropped on the way back.
		onMain(func() { s.SettingsSetConfirm(func(string, string, ...string) int { return answerDiscard }) })
		settingsTab(s, 2)
		waitFor(2*time.Second, func() bool { return strings.Contains(page.probe().Text, "indentation") })
		page.setValue("[format]\nindentation = 7\n")
		waitFor(2*time.Second, func() bool { return page.probe().Dirty })

		var tab int

		onMain(func() {
			s.SettingsSetConfirm(func(string, string, ...string) int { return answer })
			s.SettingsSelectTab(0)
		})
		waitFor(loadTimeout, func() bool {
			var level int
			onMain(func() {
				if v := s.SettingsView(); v != nil {
					level = int(v.Tab.Level)
				}
			})
			tab = level

			return answer == answerCancel || tab == 0
		})
		onMain(func() { s.SettingsSetConfirm(nil) })

		r.Prompts = append(r.Prompts, map[int]string{answerSave: "save", answerDiscard: "discard", answerCancel: "cancel"}[answer]+
			" tab="+[]string{"User", "Library", "Workbook"}[tab]+" file="+strings.ReplaceAll(strings.TrimSpace(readText(wbFile)), "\n", "|"))
	}

	settingsTab(s, 2)
}

func (r *settingsResult) shot(s *ui.Shell, dir, name string) {
	time.Sleep(settleDelay)

	var err error

	onMain(func() { err = appkit.WriteWindowPNG(s.PreferencesWindow(), filepath.Join(dir, name)) })

	if err != nil {
		name = "✕ " + name + ": " + err.Error()
	}

	r.Shots = append(r.Shots, name)
}

// visibleView finds the shown view with an identifier in the Settings
// window (main thread).
func visibleView(s *ui.Shell, id string) objc.ID {
	var walk func(v objc.ID) objc.ID

	walk = func(v objc.ID) objc.ID {
		if objc.Send[bool](v, "isHiddenOrHasHiddenAncestor") {
			return objc.Nil
		}

		if objc.GoString(objc.Msg(v, "identifier")) == id {
			return v
		}

		for _, sub := range objc.ArrayItems(objc.Msg(v, "subviews")) {
			if found := walk(sub); found != objc.Nil {
				return found
			}
		}

		return objc.Nil
	}

	return walk(objc.Msg(s.PreferencesWindow(), "contentView"))
}

func clickVisible(s *ui.Shell, id string) {
	if v := visibleView(s, id); v != objc.Nil {
		objc.Msg(v, "performClick:", objc.Nil)
	}
}

// rowFind finds a view by identifier inside a setting's row, which the
// list makes on demand and may not show (main thread).
func rowFind(s *ui.Shell, path, id string) objc.ID {
	var walk func(v objc.ID) objc.ID

	walk = func(v objc.ID) objc.ID {
		if objc.GoString(objc.Msg(v, "identifier")) == id {
			return v
		}

		for _, sub := range objc.ArrayItems(objc.Msg(v, "subviews")) {
			if found := walk(sub); found != objc.Nil {
				return found
			}
		}

		return objc.Nil
	}

	if row := s.SettingsRowView(path); row != objc.Nil {
		return walk(row)
	}

	return objc.Nil
}

func rowClick(s *ui.Shell, path, id string) {
	if v := rowFind(s, path, id); v != objc.Nil {
		objc.Msg(v, "performClick:", objc.Nil)
	}
}

// labelSet types into a field of the labels row.
func labelSet(s *ui.Shell, id, text string) {
	if v := rowFind(s, "labels", id); v != objc.Nil {
		objc.Msg(v, "setStringValue:", objc.String(text))
	}
}

func readText(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}

	return string(b)
}

// labelLines returns the key = value lines under [labels].
func labelLines(text string) []string {
	var out []string

	in := false

	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)

		switch {
		case strings.HasPrefix(line, "["):
			in = line == "[labels]"
		case in && line != "":
			out = append(out, line)
		}
	}

	return out
}

func formatSetting(v any) string {
	b, _ := json.Marshal(v)

	return string(b)
}

// editorPage wraps the TOML view's page for the smoke test.
type editorPage struct {
	s    *ui.Shell
	eval func(string)
}

func newEditorPage(s *ui.Shell) *editorPage {
	page, eval := s.SettingsPage()
	if page == nil {
		return nil
	}

	return &editorPage{s: s, eval: eval}
}

func (e *editorPage) ready() bool {
	page, _ := e.s.SettingsPage()

	return page != nil && page.Ready()
}

func (e *editorPage) probe() settingsProbe {
	got := make(chan json.RawMessage, 1)

	onMain(func() {
		page, _ := e.s.SettingsPage()
		if page == nil {
			got <- nil

			return
		}

		page.OnProbe = func(raw json.RawMessage) {
			select {
			case got <- raw:
			default:
			}
		}
		page.Probe()
	})

	var p settingsProbe

	select {
	case raw := <-got:
		_ = json.Unmarshal(raw, &p)
	case <-time.After(loadTimeout):
	}

	return p
}

func (e *editorPage) setValue(text string) {
	b, _ := json.Marshal(text)
	onMain(func() {
		if _, eval := e.s.SettingsPage(); eval != nil {
			eval("monaco.editor.getModels()[0].setValue(" + string(b) + ")")
		}
	})
}

func (e *editorPage) save() {
	onMain(func() {
		if page, _ := e.s.SettingsPage(); page != nil {
			page.Save()
		}
	})
}

// waitFor polls cond off the main thread until it holds or time runs out.
func waitFor(timeout time.Duration, cond func() bool) {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) && !cond() {
		time.Sleep(100 * time.Millisecond)
	}
}

// countWebContent counts WebKit's WebContent processes on the machine.
func countWebContent() int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "/usr/bin/pgrep", "-f", "com.apple.WebKit.WebContent").Output()
	if err != nil {
		return 0
	}

	return len(strings.Fields(string(out)))
}

func settingsChecks(rep *Report, r settingsResult) {
	rep.check("settings-search", slices.Equal(r.Search, []string{"format.keyword_style"}) && slices.Contains(r.Modified, "format.keyword_style") &&
		slices.Equal(r.Sections, []string{"This Mac", "Editor", "Labels", "File"}),
		"keyword case → %v; @modified → %v; sidebar %v %s", r.Search, r.Modified, r.Sections, r.Err)
	rep.check("settings-zebra-rows", r.ZebraRows == [3][2]bool{{true, true}, {false, false}, {true, true}},
		"results and preview at default, after click and after Reset: %v", r.ZebraRows)
	rep.check("settings-checkbox", strings.Contains(r.MinimapFile, "[ui.editor]\nminimap = false") &&
		strings.HasPrefix(r.MinimapFile, "# smoke\n") && r.Minimap != nil && !*r.Minimap,
		"user file %q; Monaco minimap %v", r.MinimapFile, r.Minimap)
	rep.check("settings-reset", strings.HasPrefix(r.ResetFile, "# smoke\n") && !strings.Contains(r.ResetFile, "minimap") &&
		strings.Contains(r.ResetFile, "keyword_style"),
		"user file after Reset %q", r.ResetFile)
	rep.check("settings-labels", slices.Equal(r.Labels, []string{`team = "data"`}) && r.Scrolled > 0,
		"labels %q; scrolled %v after the Labels link", r.Labels, r.Scrolled)
	rep.check("settings-invalid-value", strings.Contains(r.BadValue, "whole number") && r.BadFile == "",
		"error %q; workbook file %q", r.BadValue, r.BadFile)
	rep.check("settings-new-folder-file", r.Workbook == "[format]\nkeyword_style = \"LOWER_CASE\"\n" &&
		strings.HasPrefix(strings.TrimSpace(r.Formatted), "select"),
		"workbook file %q; formatted %q", r.Workbook, r.Formatted)
	rep.check("settings-marker", r.UserMarker == "the Workbook file decides this", "User keyword_style marker %q", r.UserMarker)
	rep.check("settings-external-edit", r.ExternalRow == "6", "indentation after another program's edit: %s", r.ExternalRow)
	rep.check("settings-workbook-menu", filepath.Base(r.OtherWB) == "zz-settings-smoke" && strings.Contains(r.Unresolved, "could not be resolved"),
		"workbook %q; banner %q", r.OtherWB, r.Unresolved)
	rep.check("settings-read-only", strings.HasPrefix(r.ReadOnly, "This file can only be edited as text") && strings.Contains(r.ReadOnly, "Line 2") &&
		len(r.EnabledReadOnly) == 0, "banner %q; enabled controls %v", r.ReadOnly, r.EnabledReadOnly)
	rep.check("settings-toml-page", r.Page.Language == "toml" && r.Page.HeaderToken == "namespace" &&
		r.Page.Text == r.Workbook && r.Page.Themed && !r.Page.Dirty,
		"probe %+v", r.Page)
	rep.check("settings-toml-refuses", strings.HasPrefix(r.BadSave, "Not saved") && r.BadSaveFile == r.Workbook,
		"banner %q; file %q", r.BadSave, r.BadSaveFile)
	rep.check("settings-toml-save", r.Saved == "# from TOML\n[format]\nindentation = 4\n" && !r.SavedProbe.Dirty,
		"file %q; probe %+v", r.Saved, r.SavedProbe)
	rep.check("settings-unsaved-prompt", slices.Equal(r.Prompts, []string{
		"cancel tab=Workbook file=# from TOML|[format]|indentation = 4",
		"discard tab=User file=# from TOML|[format]|indentation = 4",
		"save tab=User file=[format]|indentation = 7",
	}), "%q", r.Prompts)
	rep.check("settings-changed-on-disk", strings.HasPrefix(r.Changed, "The file changed on disk") && r.Reloaded == "[format]\nindentation = 3\n",
		"banner %q; page after Reload %q", r.Changed, r.Reloaded)
	rep.check("settings-toml-release", r.CloseKept && r.Released && r.TOMLProcess > 0 && r.TOMLProcess != r.EditorProcess && r.TOMLProcessGone,
		"Cancel kept the window %v; TOML view's WebContent pid %d (editor's %d), ended after closing %v; page released %v",
		r.CloseKept, r.TOMLProcess, r.EditorProcess, r.TOMLProcessGone, r.Released)
	rep.check("settings-status", strings.Contains(r.Status, "Saved ui.editor.tab_size"),
		"status line after the write %q", r.Status)
	rep.check("settings-reveal", r.RevealFull, "a field half out of view was fully shown on focus: %v", r.RevealFull)
	rep.check("settings-search-scroll", math.Abs(r.SearchScroll[2]-r.SearchScroll[0]) < 1 && r.SearchScroll[1] < 1,
		"list offset before the search %.0f, during %.0f, after clearing %.0f", r.SearchScroll[0], r.SearchScroll[1], r.SearchScroll[2])
	rep.check("settings-labels-in-view", r.LabelsInView, "the Labels header fully shown after its link: %v", r.LabelsInView)
	rep.check("settings-long-description", r.DescShort != "" && len(r.DescFull) > len(r.DescShort) &&
		strings.HasPrefix(r.DescFull, strings.TrimSuffix(r.DescShort, "…")) && r.DescLink == "Show less",
		"short %q, expanded link %q", r.DescShort, r.DescLink)
	rep.check("settings-sidebar-follows", r.SectionEditor == "Editor" && r.SectionLabels == "Labels",
		"sidebar emphasis after the Editor link %q, after the Labels link %q", r.SectionEditor, r.SectionLabels)
	rep.check("settings-read-only-state", r.ReadOnlyState == "On" && r.ReadOnlyBoxHidden,
		"read-only check box shows %q, box hidden %v", r.ReadOnlyState, r.ReadOnlyBoxHidden)
	rep.check("settings-fields-stay", r.FieldFocus && r.FieldDrift < 1 && strings.Contains(r.FieldFile, "tab_size = 5"),
		"second field focused %v, list moved %.0f pt, user file %q; %s", r.FieldFocus, r.FieldDrift, r.FieldFile, r.FieldProbe)
	rep.check("settings-screenshots", len(r.Shots) == 6 && !slices.ContainsFunc(r.Shots, func(s string) bool { return strings.HasPrefix(s, "✕") }),
		"%q", r.Shots)
}
