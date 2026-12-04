//go:build darwin

package smoke

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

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
	OffMenuShown   bool // View › Lineage enabled while off
	OffCommand     bool // bqui.showLineage enabled while off
	OffTab         int  // the tab after running bqui.showLineage while off
	OffParsed      int64
	OffRetained    bool // a scene, layout or buffer kept while off
	OnSegments     int
	OnTab          int
	Err            string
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

	onMain(func() {
		s.ApplyUserSettings()
		r.OffSegments = s.Tabs().SegmentCount()
		st, ok := appkit.MenuItemByID(s.NSApp, "bqui.showLineage")
		r.OffMenuShown = ok && st.Enabled
		r.OffCommand = s.CommandEnabled("bqui.showLineage")
		s.ShowBottomTab(ui.TabLineage)
		r.OffTab = s.SelectedTab()
		before = s.LineagePipeline().Parsed()
		s.Editor.AppendText("-- edited while lineage is off\n")
	})

	// Long enough for bqpls, the 250 ms debounce and a fetch.
	time.Sleep(2 * time.Second)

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
		s.ApplyUserSettings()
		r.OnSegments, r.OnTab = s.Tabs().SegmentCount(), s.SelectedTab()
	})
}

func lineageSwitchChecks(rep *Report, r lineageSwitchResult) {
	rep.check("lineage-stale", r.Grey && strings.HasPrefix(r.GreyBanner, "SQL does not parse (line") && !r.GreyClickMoved && r.Cleared,
		"grey %v, banner %q, a click moved the editor %v, cleared after the fix %v", r.Grey, r.GreyBanner, r.GreyClickMoved, r.Cleared)
	rep.check("lineage-off", r.Err == "" && r.OffSegments == 7 && !r.OffMenuShown && !r.OffCommand && r.OffTab != ui.TabLineage &&
		r.OffParsed == 0 && !r.OffRetained && r.OnSegments == 8 && r.OnTab == ui.TabJSON,
		"off: %d segments, menu item enabled %v, command %v, tab %d, %d statements parsed after an edit, graph kept %v; "+
			"on: %d segments, tab %d (want JSON) %s",
		r.OffSegments, r.OffMenuShown, r.OffCommand, r.OffTab, r.OffParsed, r.OffRetained, r.OnSegments, r.OnTab, r.Err)
}
