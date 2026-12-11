//go:build darwin

package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// A service with a problem gets Show Full Error… in the health popover;
// it opens a window with the whole error, selectable and copyable, which
// the tooltip and popover shorten. A service without one has no button.
func TestHealthFullErrorWindow(t *testing.T) {
	s := newReleaseShell(t)

	full := "bigquery api error: http 500: " + strings.Repeat("The service is unavailable. ", 40) + "END"
	snap := app.HealthSnapshot{Services: []app.ServiceHealth{
		app.BigQueryHealth(true, app.RetryState{}, "proj-a", nil),
		app.CatalogHealth(true, catalog.CatalogIndexStatus{
			Enabled: true, LastError: full, LastErrorScope: "tables of proj-a.sales",
			LastErrorAt: time.Date(2026, 12, 10, 14, 3, 12, 0, time.UTC),
		}),
	}}
	want := snap.Services[1].ProblemText()

	if !strings.HasSuffix(want, full) || len(snap.Services[1].Detail) >= len(full) {
		t.Fatalf("the fixture's detail must be shorter than its problem: %d vs %d bytes", len(snap.Services[1].Detail), len(full))
	}

	onMain(t, func() {
		h := s.healthBar
		h.ensurePopover()
		h.syncPopover(snap)

		if len(h.rows) != 2 {
			t.Errorf("rows = %d, want 2", len(h.rows))

			return
		}

		if !objc.Send[bool](h.rows[0].fullError, "isHidden") {
			t.Error("BigQuery is fine, yet its row offers Show Full Error…")
		}

		if objc.Send[bool](h.rows[1].fullError, "isHidden") {
			t.Error("the Catalog row's Show Full Error… is hidden")
		}

		// 512 characters: the request's name, then the error.
		if tip := snap.ToolTip(); !strings.Contains(tip, "tables of proj-a.sales: "+full[:480]) {
			t.Errorf("tooltip shows under 512 characters of the request and error:\n%s", tip)
		}

		objc.Msg(h.rows[1].fullError, "performClick:", objc.Nil)

		win, shown := s.HealthErrorWindow()
		if win == objc.Nil {
			t.Error("Show Full Error… opened no window")

			return
		}

		if shown != want || s.healthError.text.String() != want {
			t.Errorf("window text = %q, want %q", s.healthError.text.String(), want)
		}

		if title := objc.GoString(objc.Msg(win, "title")); title != "Catalog Error" {
			t.Errorf("window title = %q", title)
		}

		// The app icon and a bold heading lead the window, as in an alert.
		w := s.healthError
		if img := objc.Msg(w.icon, "image"); img == objc.Nil || img != objc.Msg(s.NSApp, "applicationIconImage") {
			t.Error("the error window does not show the app icon")
		}

		if objc.Msg(w.icon, "window") != win || objc.Send[bool](w.icon, "isHidden") {
			t.Error("the app icon is not in the error window")
		}

		if got := appkit.StringValue(w.heading); got != "Catalog Error" {
			t.Errorf("heading = %q, want Catalog Error", got)
		}

		if !objc.Send[bool](win, "isVisible") {
			t.Error("the error window is not on screen")
		}

		if !objc.Send[bool](s.healthError.text.View, "isSelectable") {
			t.Error("the error text is not selectable")
		}

		appkit.CopyToPasteboard("-marker-")
		objc.Msg(s.healthError.copyBtn, "performClick:", objc.Nil)

		if got := appkit.PasteboardString(); got != want {
			t.Errorf("Copy put %q on the pasteboard, want the error", got)
		}

		// Once the index recovers, the row offers nothing.
		recovered := app.HealthSnapshot{Services: []app.ServiceHealth{
			snap.Services[0],
			app.CatalogHealth(true, catalog.CatalogIndexStatus{Enabled: true}),
		}}
		h.syncPopover(recovered)

		if !objc.Send[bool](h.rows[1].fullError, "isHidden") {
			t.Error("a healthy Catalog row still offers Show Full Error…")
		}

		// Closing the last editor window closes the error window too.
		s.closeAppWindows()
	})

	waitMain(t, "the error window to close", func() bool {
		win, _ := s.HealthErrorWindow()

		return win == objc.Nil
	})
}
