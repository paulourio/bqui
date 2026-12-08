//go:build darwin

package ui

import (
	"context"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// The preview lane is held until the next main-thread turn. A finished read
// cannot repaint until then, even with a fast source.
func TestPickerSelectionClearsPreviousPreview(t *testing.T) {
	var text, key string
	onMain(t, func() {
		previous := picker.Hit{Key: picker.Key{Source: picker.Queries, Name: "alpha"}, Title: "alpha"}
		next := picker.Hit{Key: picker.Key{Source: picker.Queries, Name: "beta"}, Title: "beta"}
		w := pickerWindow{
			rows: []picker.Hit{previous, next}, selected: previous, index: 0,
			preview: appkit.NewTextView(), action: appkit.Button("Open", func() {}),
			ctx: t.Context(), previewQueue: make(chan pickerPreview, 1),
		}
		w.preview.SetSpans([]appkit.Span{{Text: "alpha\nSELECT 1 AS alpha"}})
		w.selectRow(1)
		defer w.stopPreview()
		text = objc.GoString(objc.Msg(w.preview.View, "string"))
		key = w.selected.Key.Name
	})
	if key != "beta" {
		t.Fatalf("next row selection = %q", key)
	}
	if text != "" {
		t.Errorf("selected %q, preview %q", key, text)
	}
}

type pickerJobPageFixture struct{ app.JobsBackend }

func (pickerJobPageFixture) ListJobs(_ context.Context, _ bq.JobFilter) (*bq.JobPage, error) {
	return &bq.JobPage{Jobs: []*bigquery.JobListJobs{{
		JobReference:  &bigquery.JobReference{ProjectId: "synthetic-project", Location: "US", JobId: "synthetic-no-sql"},
		Configuration: &bigquery.JobConfiguration{JobType: "QUERY"},
		State:         "DONE",
	}}}, nil
}

func TestPickerInspectsJobWithoutSQL(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 'unchanged'")
	ref := bq.JobRef{Project: "synthetic-project", Location: "US", JobID: "synthetic-no-sql"}
	path := s.Workspace.Tab().File
	onMain(t, func() {
		s.opts.Jobs = pickerJobPageFixture{s.opts.Jobs}
		s.History.Model.Reload(ref.Project, false)
		s.openPicker()
		w := s.searchWin
		w.request.Sources = picker.Jobs
		w.request.Prompt = ref.JobID
		w.search()
	})
	await := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var done bool
			onMain(t, func() { done = check() })
			if done {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("picker native condition timed out")
	}
	await(func() bool {
		w := s.searchWin
		return w != nil && w.index >= 0 && w.index < len(w.rows) && w.rows[w.index].Key.Job() == ref
	})
	onMain(t, func() { s.searchWin.activate() })
	await(func() bool {
		j := s.Inspector.job
		return s.searchWin == nil && j != nil && j.ref == ref
	})
	if _, draft := s.Workspace.Draft(); draft || s.Workspace.Tab().File != path {
		t.Fatal("SQL-less job activation replaced the open document")
	}
}

func TestPickerPanelRectProportionalAndClamped(t *testing.T) {
	screen := appkit.MakeRect(0, 0, 1920, 1080)

	// Standard 1280x800 parent window scales proportionally and centers.
	r := pickerPanelRect(appkit.MakeRect(320, 140, 1280, 800), screen)
	if r.Size.Width != 1075 || r.Size.Height != 640 {
		t.Errorf("1280x800 size = %vx%v, want 1075x640", r.Size.Width, r.Size.Height)
	}
	if r.Origin.X != 423 || r.Origin.Y != 220 {
		t.Errorf("1280x800 origin = (%v, %v), want (423, 220)", r.Origin.X, r.Origin.Y)
	}

	// Large desktop parent caps at the maximum comfortable dimensions.
	big := pickerPanelRect(appkit.MakeRect(0, 0, 2560, 1440), appkit.MakeRect(0, 0, 2560, 1440))
	if big.Size.Width != pickerPanelMaxWidth || big.Size.Height != pickerPanelMaxHeight {
		t.Errorf("2560x1440 size = %vx%v, want %vx%v", big.Size.Width, big.Size.Height, pickerPanelMaxWidth, pickerPanelMaxHeight)
	}

	// Small parent uses the floor, clamped inside a small screen and shifted onscreen.
	small := pickerPanelRect(appkit.MakeRect(-100, 20, 700, 480), appkit.MakeRect(0, 0, 1000, 620))
	if small.Size.Width != 960 || small.Size.Height != 580 {
		t.Errorf("small parent size = %vx%v, want 960x580", small.Size.Width, small.Size.Height)
	}
	if small.Origin.X < 0 || small.Origin.Y < 0 || small.Origin.X+small.Size.Width > 1000 || small.Origin.Y+small.Size.Height > 620 {
		t.Errorf("small parent rect %+v extends outside screen", small)
	}

	// Missing screen falls back cleanly to proportional sizing.
	noScreen := pickerPanelRect(appkit.MakeRect(100, 100, 1400, 900), appkit.Rect{})
	if noScreen.Size.Width != 1176 || noScreen.Size.Height != 720 {
		t.Errorf("no-screen size = %vx%v, want 1176x720", noScreen.Size.Width, noScreen.Size.Height)
	}
}

func TestPickerSearchesLoadedExplorerTree(t *testing.T) {
	s := newReleaseShell(t)
	_ = openExplorerFixture(t, s)

	await := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var done bool
			onMain(t, func() { done = check() })
			if done {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("picker explorer search timed out")
	}

	onMain(t, func() { s.openPicker() })
	t.Cleanup(func() { onMain(t, func() { s.closePicker() }) })

	for _, query := range []string{"shakespeare", "tb:shakes", "ds:samples shakes"} {
		onMain(t, func() {
			w := s.searchWin
			w.request.Prompt = query
			w.search()
		})
		await(func() bool {
			w := s.searchWin
			if w == nil {
				return false
			}
			for _, row := range w.rows {
				if row.Key.Source == picker.Catalog && row.Object.Name == "shakespeare" {
					return true
				}
			}
			return false
		})
	}
}
