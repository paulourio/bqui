//go:build darwin

package smoke

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// settingsOpenPhase opens the Settings window, visits every tab and the
// TOML view. Ops are the open and each tab's first visit; the main-thread
// lag of the phase shows whether building the rows blocks input.
func settingsOpenPhase(s *ui.Shell, ph *phaseRun, webBefore int) ([]time.Duration, string) {
	var ops []time.Duration

	t0 := time.Now()

	onMain(s.ShowPreferences)

	if !waitMain(loadTimeout, s.SettingsBuilt) {
		ph.fail("the User tab never finished building")
	}

	ops = append(ops, time.Since(t0))

	for _, tab := range []int{1, 2, 0} {
		t := time.Now()

		settingsTab(s, tab)
		ops = append(ops, time.Since(t))
	}

	t := time.Now()

	onMain(func() { s.SettingsShowTOML(true) })

	if !waitMain(loadTimeout, func() bool { page := newEditorPage(s); return page != nil && page.ready() }) {
		ph.fail("the TOML view never became ready")
	}

	ph.timing("toml_ready", time.Since(t))

	open := countWebContent()
	ph.count("webcontent_before", int64(webBefore))
	ph.count("webcontent_open", int64(open))
	ph.count("webcontent_rss_kb_open", webContentRSS())

	if open <= webBefore {
		ph.fail("the TOML view added no WebContent process (%d before, %d open)", webBefore, open)
	}

	return ops, fmt.Sprintf("open, 3 tab visits, TOML view; WebContent %d → %d", webBefore, open)
}

// settingsClosedPhase closes the window and waits for the TOML view's
// WebContent process to end.
func settingsClosedPhase(s *ui.Shell, ph *phaseRun, webBefore int) ([]time.Duration, string) {
	t0 := time.Now()

	onMain(func() { objc.Msg(s.PreferencesWindow(), "performClose:", objc.Nil) })
	waitFor(10*time.Second, func() bool { return countWebContent() <= webBefore })

	closed := countWebContent()
	ph.count("webcontent_closed", int64(closed))
	ph.count("webcontent_rss_kb_closed", webContentRSS())

	if closed > webBefore {
		ph.fail("%d WebContent processes after closing Settings, %d before opening it", closed, webBefore)
	}

	return []time.Duration{time.Since(t0)}, fmt.Sprintf("WebContent %d after closing", closed)
}

// webContentRSS sums the resident size of WebKit's WebContent processes in
// KiB.
func webContentRSS() int64 {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pids, err := exec.CommandContext(ctx, "/usr/bin/pgrep", "-f", "com.apple.WebKit.WebContent").Output()
	if err != nil {
		return 0
	}

	list := strings.Join(strings.Fields(string(pids)), ",")
	if list == "" {
		return 0
	}

	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "rss=", "-p", list).Output()
	if err != nil {
		return 0
	}

	var sum int64

	for f := range strings.FieldsSeq(string(out)) {
		if n, err := strconv.ParseInt(f, 10, 64); err == nil {
			sum += n
		}
	}

	return sum
}
