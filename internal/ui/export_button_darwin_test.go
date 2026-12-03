//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
)

// TestExportButtonRescale checks a live font_size change (13 → 18 → 13)
// re-measures the Export as button: the title stays whole and the width
// fitStatusLine reads matches the new size.
func TestExportButtonRescale(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	t.Cleanup(func() { onMain(t, func() { appkit.SetUIFontSize(theme.DefaultUIFontSize) }) })

	onMain(t, func() {
		s := buttonShell(t)
		p := s.Results
		p.Show(r)
		appkit.SetFrameSize(p.View, 2000, 300)

		b := p.ExportButtonView()
		title, _ := p.ExportButton()

		for _, size := range []float64{18, theme.DefaultUIFontSize} {
			old := appkit.UIFontSize()
			appkit.SetUIFontSize(size)
			appkit.RescaleView(p.View, size/old) // as appkit.RescaleWindows does
			p.rescaleUI()

			l := appkit.MeasureTitledIcon(b)
			want := appkit.TitledIconWidth(exportIcon, title)

			if compact, _ := p.StatusLineForm(); !l.Fits || compact || p.exportTitleW != want {
				t.Errorf("font_size %v: drawn %+v, compact %v, measured width %v, want %v", size, l, compact, p.exportTitleW, want)
			}
		}
	})
}

// buttonShell is a shell with a results pane, its Export as hook and a
// saved state without a database (main thread).
func buttonShell(t *testing.T) *Shell {
	t.Helper()

	st, err := app.OpenState(app.StateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	s := &Shell{App: &App{State: st}}
	s.Results = newResultsPane(objc.Main)
	s.Results.Notify = func(string) {}
	s.Results.ExportAs = s.exportAs
	keepView(s.Results.View)

	return s
}

// TestExportButtonVisibility checks the button shows only for a finished
// run with a grid, and never without the hook (the preview pane).
func TestExportButtonVisibility(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	onMain(t, func() {
		s := buttonShell(t)
		p := s.Results

		if _, shown := p.ExportButton(); shown {
			t.Error("shown before any run")
		}

		p.Show(r)

		if title, shown := p.ExportButton(); !shown || title != "Export as CSV…" {
			t.Errorf("after a run with rows: %q, shown %v", title, shown)
		}

		grid := p.grid
		for _, c := range []struct {
			name  string
			state app.RunState
			grid  bool
		}{
			{"DDL without a grid", app.RunDone, false},
			{"failed", app.RunFailed, true},
			{"cancelled", app.RunCancelled, true},
			{"running", app.RunRunning, true},
		} {
			p.snap.State, p.grid = c.state, nil
			if c.grid {
				p.grid = grid
			}

			p.SyncExportButton()

			if _, shown := p.ExportButton(); shown {
				t.Errorf("%s: shown", c.name)
			}
		}

		p.snap.State, p.grid = app.RunDone, grid
		p.Reset()

		if _, shown := p.ExportButton(); shown {
			t.Error("shown after Reset")
		}

		preview := newResultsPane(objc.Main) // no ExportAs, as in the inspector
		keepView(preview.View)
		preview.Show(r)

		if _, shown := preview.ExportButton(); shown {
			t.Error("shown in a pane without ExportAs")
		}
	})
}

// TestExportButtonFollowsPick checks the title follows an Export Results
// pick, that a columnar pick the result cannot take shows CSV and keeps
// the pick, and that a click asks where to save in the button's format.
func TestExportButtonFollowsPick(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	var asked []string

	SetSaveFile(func(title, name string) (string, bool) {
		asked = append(asked, title+" "+name)

		return "", false
	})
	t.Cleanup(func() { SetSaveFile(nil) })

	onMain(t, func() {
		s := buttonShell(t)
		s.Results.Show(r)

		ndjson, _ := app.ExportChoiceByID("ndjson")
		s.pickExportFormat(ndjson)

		if title, _ := s.Results.ExportButton(); title != "Export as NDJSON…" {
			t.Errorf("after an NDJSON pick: %q", title)
		}

		s.Results.ClickExport()

		parquet, _ := app.ExportChoiceByID("parquet")
		s.pickExportFormat(parquet)

		if title, _ := s.Results.ExportButton(); title != "Export as CSV…" || s.savedState().ExportFormat() != "parquet" {
			t.Errorf("after a Parquet pick without Storage: %q, saved %q", title, s.savedState().ExportFormat())
		}
	})

	job := r.Snapshot().Job.JobID
	if len(asked) != 1 || asked[0] != "Export NDJSON "+job+".ndjson" {
		t.Errorf("save panels %q", asked)
	}
}

// TestExportButtonNative checks the Export as button is a native toolbar-
// style control, not a web link: a titled icon button in the neutral
// tint without underline, glyph and title when wide, the glyph alone
// when narrow.
func TestExportButtonNative(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	onMain(t, func() {
		s := buttonShell(t)
		p := s.Results
		p.Show(r)

		b := p.ExportButtonView()
		hasImage := func() bool { return objc.Msg(b, "image") != objc.Nil }
		label := func() string { return objc.GoString(objc.Msg(b, "title")) }

		if appkit.IsLinkButton(b) || !appkit.IsIconButton(b) || appkit.IconTint(b) != "rest" || appkit.TitleUnderlined(b) {
			t.Errorf("link %v, icon button %v, tint %s, underlined %v",
				appkit.IsLinkButton(b), appkit.IsIconButton(b), appkit.IconTint(b), appkit.TitleUnderlined(b))
		}

		need := appkit.MeasureText(p.status, 0).Width

		appkit.SetFrameSize(p.View, need+400, 300)

		if !hasImage() || label() != "Export as CSV…" {
			t.Errorf("wide: image %v, title %q", hasImage(), label())
		}

		appkit.SetFrameSize(p.View, need/2, 300)

		if title, _ := p.ExportButton(); !hasImage() || label() != "" || title != "Export as CSV…" {
			t.Errorf("narrow: image %v, title %q, tooltip %q", hasImage(), label(), title)
		}
	})
}

// TestStatusLineFits checks how the status line fits the pane's width while
// the Export as button shows: its title when everything fits, an icon
// (title in the tooltip) when narrow, and the status cut to one line (whole
// text in its tooltip) when narrower still; wide again restores both.
func TestStatusLineFits(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	onMain(t, func() {
		s := buttonShell(t)
		p := s.Results
		p.Show(r)

		status := p.StatusText()
		need := appkit.MeasureText(p.status, 0).Width

		for _, c := range []struct {
			name         string
			width        float64
			compact, cut bool
		}{
			{"wide", need + 400, false, false},
			{"narrow", need + 2*statusInset + statusGap + statusTextPad + appkit.TitledIconWidth(exportIcon, "") + 10, true, false},
			{"narrower", need / 2, true, true},
			{"wide again", need + 400, false, false},
		} {
			appkit.SetFrameSize(p.View, c.width, 300)

			compact, cut := p.StatusLineForm()
			if compact != c.compact || cut != c.cut {
				t.Errorf("%s (%.0f pt): icon %v, cut %v; want %v, %v", c.name, c.width, compact, cut, c.compact, c.cut)
			}

			if title, shown := p.ExportButton(); !shown || title != "Export as CSV…" {
				t.Errorf("%s: button %q, shown %v", c.name, title, shown)
			}

			tip := objc.GoString(objc.Msg(p.status, "toolTip"))
			if want := map[bool]string{true: status, false: ""}[c.cut]; tip != want {
				t.Errorf("%s: status tooltip %q, want %q", c.name, tip, want)
			}
		}
	})
}
