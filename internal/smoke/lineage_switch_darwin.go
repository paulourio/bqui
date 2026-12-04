//go:build darwin

package smoke

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/ui"
)

// lineageStaleDelay replaces the 2 s grey delay in the smoke run.
const lineageStaleDelay = 200 * time.Millisecond

// lineageSwitchResult captures the broken-SQL and switch parts of the
// lineage flow.
type lineageSwitchResult struct {
	Grey, Cleared  bool
	GreyBanner     string
	GreyClickMoved bool
	OffSegments    int
	OffMenuEnabled bool // View › Lineage enabled while off
	OffCommand     bool // bqui.showLineage enabled while off
	OffTab         int  // the tab after running bqui.showLineage while off
	OffParsed      int64
	OffRetained    bool // a scene, layout or buffer kept while off
	OnSegments     int
	OnTab          int
	// The ⌃⌘ digits after each switch: what ⌃⌘4 runs, the key Execution
	// Details shows, and the tabs ⌃⌘4 and ⌃⌘8 select.
	OffKeys, OnKeys lineageKeys
	Err             string
}

// lineageStale breaks the SQL, waits for the grey graph and checks that
// a click no longer moves the editor; then fixes it.
func lineageStale(s *ui.Shell, r *lineageSwitchResult) {
	onMain(func() {
		s.SetLineageStaleDelay(lineageStaleDelay)
		s.Editor.AppendText("SELECT id FROM WHERE;\n") // has lineage keywords, so it is parsed and fails
	})

	r.Grey = waitMain(loadTimeout, func() bool { return s.Lineage().Alpha() < 0.5 })

	onMain(func() {
		p := s.Lineage()
		if b := p.Banners(); len(b) > 0 {
			r.GreyBanner = b[0]
		}

		before := [2]int{}
		before[0], before[1] = s.Editor.LastGoTo()

		if sc, lay := p.Scene(), p.Layout(); sc != nil && lay != nil {
			if i := sceneElem(sc, "prod.events"); i >= 0 {
				rect := lay.Rects[i]
				p.Click(dag.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}, 1)
			}
		}

		after := [2]int{}
		after[0], after[1] = s.Editor.LastGoTo()
		r.GreyClickMoved = after != before

		s.Editor.SetText(lineageScript)
	})

	r.Cleared = waitMain(loadTimeout, func() bool { return s.Lineage().Alpha() > 0.99 })
}

// lineageSwitch turns [ui.lineage] off in the user file and on again.
func lineageSwitch(s *ui.Shell, dir string, r *lineageSwitchResult) {
	user := filepath.Join(dir, "state", bqconfig.FileName)
	old, readErr := os.ReadFile(user)

	if err := os.WriteFile(user, []byte(string(old)+"\n[ui.lineage]\nenabled = false\n"), filePerm); err != nil { //nolint:gosec // the smoke run's own settings file
		r.Err = err.Error()

		return
	}

	var before int64

	loads := 0
	onMain(func() { loads = s.KeybindingLoads() })

	onMain(func() {
		s.ApplyUserSettings()
		r.OffSegments = s.Tabs().SegmentCount()
		st, ok := appkit.MenuItemByID(s.NSApp, "bqui.showLineage")
		r.OffMenuEnabled = ok && st.Enabled
		r.OffCommand = s.CommandEnabled("bqui.showLineage")
		s.ShowBottomTab(ui.TabLineage)
		r.OffTab = s.SelectedTab()
		before = s.LineagePipeline().Parsed()
		s.Editor.AppendText("-- edited while lineage is off\n")
	})

	// Long enough for bqpls, the 250 ms debounce and a fetch.
	time.Sleep(2 * time.Second)

	r.OffKeys = pressLineageKeys(s, loads)

	onMain(func() {
		r.OffParsed = s.LineagePipeline().Parsed() - before
		r.OffRetained = s.LineageRetained()
		s.SelectTab(ui.TabJSON)
	})

	if readErr == nil {
		_ = os.WriteFile(user, old, filePerm) //nolint:gosec // the smoke run's own settings file
	} else {
		_ = os.Remove(user)
	}

	onMain(func() {
		loads = s.KeybindingLoads()
		s.ApplyUserSettings()
		r.OnSegments, r.OnTab = s.Tabs().SegmentCount(), s.SelectedTab()
	})

	r.OnKeys = pressLineageKeys(s, loads)
	onMain(func() { s.SelectTab(ui.TabResults) })
}

// lineageKeys is what the bottom tabs' ⌃⌘ digits do.
type lineageKeys struct {
	Reloaded   bool   // the keymap reloaded after the switch
	Four       string // the command ⌃⌘4 runs
	DetailsKey string // the key View › Execution Details shows
	FourTab    int    // the tab after pressing ⌃⌘4 on Results
	EightTab   int    // … and after ⌃⌘8
}

// pressLineageKeys waits for the keymap reload that follows the switch,
// then reads and presses ⌃⌘4 and ⌃⌘8.
func pressLineageKeys(s *ui.Shell, loads int) lineageKeys {
	var k lineageKeys

	k.Reloaded = waitMain(loadTimeout, func() bool { return s.KeybindingLoads() > loads })

	ctrlCmd := uint64(nsControlKey | nsCommandKey)

	onMain(func() {
		if sc, err := app.ParseShortcut("ctrl+cmd+4"); err == nil {
			k.Four, _, _ = s.Keymap().Lookup([]app.Shortcut{sc}, 0)
		}

		st, _ := appkit.MenuItemByID(s.NSApp, "bqui.showExecutionDetails")
		k.DetailsKey = st.Key
		s.SelectTab(ui.TabResults)
		sendKey(s, "4", ctrlCmd)
	})
	waitMain(viewKeyWait, func() bool { return s.SelectedTab() != ui.TabResults })
	onMain(func() {
		k.FourTab = s.SelectedTab()
		sendKey(s, "8", ctrlCmd)
	})
	waitMain(viewKeyWait, func() bool { return s.SelectedTab() == ui.TabHistory })
	onMain(func() { k.EightTab = s.SelectedTab() })

	return k
}

func lineageSwitchChecks(rep *Report, r lineageSwitchResult) {
	off, on := r.OffKeys, r.OnKeys
	rep.check("lineage-keys",
		off.Reloaded && off.Four == "bqui.showExecutionDetails" && off.DetailsKey == "4" && off.FourTab != ui.TabLineage &&
			on.Reloaded && on.Four == "bqui.showLineage" && on.DetailsKey == "5" && on.FourTab == ui.TabLineage && on.EightTab == ui.TabHistory,
		"off: %+v; on: %+v", off, on)
	rep.check("lineage-stale", r.Grey && strings.HasPrefix(r.GreyBanner, "SQL does not parse (line") && !r.GreyClickMoved && r.Cleared,
		"grey %v, banner %q, a click moved the editor %v, cleared after the fix %v", r.Grey, r.GreyBanner, r.GreyClickMoved, r.Cleared)
	rep.check("lineage-off", r.Err == "" && r.OffSegments == 7 && !r.OffMenuEnabled && !r.OffCommand && r.OffTab != ui.TabLineage &&
		r.OffParsed == 0 && !r.OffRetained && r.OnSegments == 8 && r.OnTab == ui.TabJSON,
		"off: %d segments, menu item enabled %v, command %v, tab %d, %d statements parsed after an edit, graph kept %v; "+
			"on: %d segments, tab %d (want JSON) %s",
		r.OffSegments, r.OffMenuEnabled, r.OffCommand, r.OffTab, r.OffParsed, r.OffRetained, r.OnSegments, r.OnTab, r.Err)
}
