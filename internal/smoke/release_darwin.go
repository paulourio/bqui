//go:build darwin

package smoke

import (
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

const (
	// menuRebuilds is how many times releaseFlow reinstalls the main menu.
	menuRebuilds = 50
	// releaseSettle bounds the wait for AppKit to drop the old menus.
	releaseSettle = 2 * time.Second
	// settledPolls is how many unchanged polls count as settled.
	settledPolls = 5
)

type releaseResult struct {
	TargetsBefore, TargetsAfter   int
	CommandsBefore, CommandsAfter int
	// Released counts the targets destroyed during the rebuilds.
	Released int
	// Control is the live-target change for one target nobody owns or
	// releases: 1 shows the count sees a leak.
	Control    int
	Registries []appkit.RegistryStat
}

// releaseFlow reinstalls the main menu menuRebuilds times: each rebuild
// frees the old items, and with them their targets and closures, so the
// live counts end where they started.
func releaseFlow(s *ui.Shell) releaseResult {
	var (
		r        releaseResult
		released int
	)

	onMain(s.RebuildMenus) // settle: the first rebuild may differ

	// Earlier flows' views can still be freeing their targets; measure
	// once the count holds still for settledPolls polls.
	last, same := -1, 0
	waitMain(releaseSettle, func() bool {
		n := objc.TargetCount()
		if n == last {
			same++
		} else {
			last, same = n, 0
		}

		return same >= settledPolls
	})

	onMain(func() {
		r.TargetsBefore, r.CommandsBefore = objc.TargetCount(), appkit.CommandCount()
		released = objc.TargetsReleased()
	})

	for range menuRebuilds {
		onMain(s.RebuildMenus)
	}

	waitMain(releaseSettle, func() bool {
		return objc.TargetCount() <= r.TargetsBefore && appkit.CommandCount() <= r.CommandsBefore
	})

	onMain(func() {
		r.TargetsAfter, r.CommandsAfter = objc.TargetCount(), appkit.CommandCount()
		r.Released = objc.TargetsReleased() - released
		r.Registries = appkit.RegistryStats()

		n := objc.TargetCount()
		leak := objc.NewTarget(func(objc.ID) {})
		r.Control = objc.TargetCount() - n
		objc.Release(leak)
	})

	return r
}

func releaseChecks(rep *Report, r releaseResult) {
	rep.check("menu-release",
		r.TargetsAfter == r.TargetsBefore && r.CommandsAfter == r.CommandsBefore && r.Released >= menuRebuilds,
		"%d rebuilds: targets %d → %d, commands %d → %d, %d targets released; registries %+v",
		menuRebuilds, r.TargetsBefore, r.TargetsAfter, r.CommandsBefore, r.CommandsAfter, r.Released, r.Registries)
	rep.check("menu-release-control", r.Control == 1, "an unowned target changed the live count by %d", r.Control)
}
