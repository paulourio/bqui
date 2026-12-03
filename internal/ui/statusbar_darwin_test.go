//go:build darwin

package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

func TestStatusBarExpiry(t *testing.T) {
	type armed struct {
		d  time.Duration
		fn func()
	}

	var (
		bar    *StatusBar
		timers []armed
	)

	onMain(t, func() {
		now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
		bar = newStatusBar(nil, objc.Main)
		objc.Retain(bar.View) // no window keeps it across the onMain calls
		bar.now = func() time.Time { return now }
		bar.after = func(d time.Duration, fn func()) func() bool {
			timers = append(timers, armed{d, fn})

			return func() bool { return true }
		}

		bar.Post(app.NewStatus(app.StatusInfo, "Saved q.sql."))

		if got := appkit.StringValue(bar.message); got != "Saved q.sql." || objc.Send[bool](bar.message, "isHidden") {
			t.Errorf("label %q (hidden %v) after posting", got, objc.Send[bool](bar.message, "isHidden"))
		}

		now = now.Add(app.InfoLifetime)
	})

	if len(timers) != 1 || timers[0].d != app.InfoLifetime {
		t.Fatalf("%d timers after an info post, want one of %v", len(timers), app.InfoLifetime)
	}

	// The timer fires on its own goroutine and renders on the main thread.
	timers[0].fn()
	onMain(t, func() {}) // runs after the render it queued

	onMain(t, func() {
		// Hidden while empty: no blank stop for VoiceOver.
		if got := appkit.StringValue(bar.message); got != "" || !objc.Send[bool](bar.message, "isHidden") {
			t.Errorf("label %q (hidden %v) once the timer fired", got, objc.Send[bool](bar.message, "isHidden"))
		}

		bar.Post(app.NewStatus(app.StatusWarning, "config: unknown key"))

		if objc.Send[bool](bar.icon, "isHidden") || timers[len(timers)-1].d != app.WarningLifetime {
			t.Errorf("warning: icon hidden %v, timer %v", objc.Send[bool](bar.icon, "isHidden"), timers[len(timers)-1].d)
		}

		n := len(timers)
		bar.Post(app.NewStatus(app.StatusProgress, "Exporting…"))

		if len(timers) != n {
			t.Error("a timer is armed for a message that never expires")
		}

		if !objc.Send[bool](bar.icon, "isHidden") || appkit.StringValue(bar.message) != "Exporting…" {
			t.Errorf("progress: icon hidden %v, label %q", objc.Send[bool](bar.icon, "isHidden"), appkit.StringValue(bar.message))
		}
	})
}

func TestShellStatusRouting(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		root := objc.Msg(s.Window, "contentViewController")
		kids := objc.ArrayItems(objc.Msg(root, "childViewControllers"))

		if len(kids) != 1 || kids[0] != s.Split {
			t.Errorf("window root children %v, want the outer split %v", kids, s.Split)
		}

		// The "✕ " prefix no longer marks an error: status is info only.
		s.status("✕ x")

		if m := s.Message(); m.Level != app.StatusInfo || s.Results.Banner.Visible() {
			t.Errorf("status(\"✕ x\") shows %+v, banner %v; want info and no banner", m, s.Results.Banner.Visible())
		}

		s.progress("Exporting a.csv…")
		s.fail("Export failed", errors.New("disk full"))

		if !s.Results.Banner.Visible() {
			t.Error("an app error did not open the results banner")
		}

		if m := s.Message(); m.Level != app.StatusError || !strings.HasPrefix(m.Text, "Export failed: disk full") {
			t.Errorf("bar shows %+v next to an app error, want its title", m)
		}

		s.progress("Exporting b.csv… 10 rows")

		if !s.Results.Banner.Visible() {
			t.Error("a progress tick hid the app error")
		}

		s.status("Saved a.sql.")

		if s.Results.Banner.Visible() {
			t.Error("the app error banner stayed after the next message")
		}

		if m := s.Message(); m.Text != "Saved a.sql." || m.Level != app.StatusInfo {
			t.Errorf("bar shows %+v", m)
		}

		if got := s.Status(); got != "" {
			t.Errorf("results status %q, want app messages kept out of it", got)
		}

		title := objc.GoString(objc.Msg(objc.Msg(s.BillingPicker(), "itemAtIndex:", int64(0)), "title"))
		if title != "bqui-test · Auto" {
			t.Errorf("billing pull-down title %q", title)
		}
	})
}

// A run's failure banner comes back once an app error that covered it
// is dismissed.
func TestShellProblemKeepsRunBanner(t *testing.T) {
	s := newReleaseShell(t)

	var r *app.Run

	onMain(t, func() { r = s.startRun("SELEC broken", nil, "") })

	if r == nil {
		t.Fatal("the run did not start")
	}

	waitDone(t, r)

	onMain(t, func() {
		runTitle, _, _ := s.Results.Banner.Text()
		if !s.Results.Banner.Visible() || runTitle == "" {
			t.Fatalf("the failed run shows no banner (state %v)", r.Snapshot().State)
		}

		s.failText("Not a project ID: “x y”.")
		s.status("Layout reset.")

		got, _, _ := s.Results.Banner.Text()
		if !s.Results.Banner.Visible() || got != runTitle {
			t.Errorf("banner %v %q after the app error went, want the run's %q", s.Results.Banner.Visible(), got, runTitle)
		}
	})
}

// A failed metadata refresh opens the results banner.
func TestShellRefreshFailure(t *testing.T) {
	s := newReleaseShell(t)

	var before uint64

	onMain(t, func() {
		before = s.refresh.done
		s.refreshMetadata("Refreshing…", func(context.Context) (catalog.RefreshStats, error) {
			return catalog.RefreshStats{}, errors.New("bqls is not running")
		})
	})

	deadline := time.Now().Add(10 * time.Second)

	for {
		var done uint64

		onMain(t, func() { done = s.refresh.done })

		if done > before || time.Now().After(deadline) {
			break
		}

		time.Sleep(10 * time.Millisecond)
	}

	onMain(t, func() {
		title, detail, _ := s.Results.Banner.Text()
		if !s.Results.Banner.Visible() || title != "Could not refresh metadata" || !strings.Contains(detail, "bqls is not running") {
			t.Errorf("banner %v %q %q after a failed refresh", s.Results.Banner.Visible(), title, detail)
		}

		if _, last := s.LastRefresh(); !strings.HasPrefix(last, "Could not refresh metadata") {
			t.Errorf("LastRefresh %q", last)
		}
	})
}
