//go:build darwin

package smoke

import (
	"fmt"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// lineageLeakCycles is how many times the leak check opens and closes
// the lineage window, and switches lineage off and on.
const lineageLeakCycles = 3

// lineageLeakResult counts the Go targets and registries around the
// cycles: they must come back to their level after one warm-up cycle.
type lineageLeakResult struct {
	Cycles                      int
	TargetsBefore, TargetsAfter int
	Registries                  string // the registries that grew
}

// lineageLeaks opens and closes the lineage window, and switches lineage
// off and on, lineageLeakCycles times each after one warm-up cycle.
func lineageLeaks(s *ui.Shell) lineageLeakResult {
	var r lineageLeakResult

	cycle := func() {
		onMain(s.OpenLineageWindow)
		waitMain(loadTimeout, func() bool { w := s.LineageWindow(); return w != nil && w.Scene() != nil })
		onMain(func() { objc.Msg(s.LineageWindowID(), "close") })
		onMain(func() { s.SetLineageOn(false) })
		onMain(func() { s.SetLineageOn(true); s.ShowBottomTab(ui.TabLineage) })
		waitMain(loadTimeout, func() bool { return s.Lineage().Scene() != nil })
	}

	settle := func() {
		time.Sleep(time.Second)
		onMain(func() {}) // the windows' deferred frees
	}

	var before []appkit.RegistryStat

	cycle()
	settle()
	onMain(func() { r.TargetsBefore, before = objc.TargetCount(), appkit.RegistryStats() })

	for range lineageLeakCycles {
		cycle()
		r.Cycles++
	}

	settle()
	onMain(func() {
		r.TargetsAfter = objc.TargetCount()

		for i, st := range appkit.RegistryStats() {
			if i < len(before) && st.Live > before[i].Live {
				r.Registries += fmt.Sprintf(" %s %d→%d", st.Name, before[i].Live, st.Live)
			}
		}
	})

	return r
}

func lineageLeakChecks(rep *Report, r lineageLeakResult) {
	rep.check("lineage-window-leaks", r.Cycles == lineageLeakCycles && r.TargetsAfter <= r.TargetsBefore && r.Registries == "",
		"%d cycles of open, close, off and on: targets %d → %d; registries that grew:%s",
		r.Cycles, r.TargetsBefore, r.TargetsAfter, r.Registries)
}
