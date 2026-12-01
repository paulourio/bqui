//go:build darwin

package ui

import (
	"context"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

func newPreviewShell(t *testing.T, fake *app.FakeBackend) *Shell {
	t.Helper()

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	return s
}

// showObject inspects the fixture object ref and opens the Preview tab,
// the way selecting it in the explorer does.
func showObject(t *testing.T, s *Shell, fake *app.FakeBackend, kind app.NodeKind, ref bq.TableRef) {
	t.Helper()

	tbl, err := fake.GetTable(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}

	info := app.ObjectInfo{Kind: kind, Project: ref.Project, Dataset: ref.Dataset, Name: ref.Table}

	onMain(t, func() {
		s.Inspector.ShowTable(info, tbl)
		s.Inspector.SelectSegment(segPreview)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
	})
}

// The view prompt and the preview pane's empty text are both centered on
// the Preview tab: while the prompt shows, no other text may print over
// it. Showing a table afterwards brings the empty text back.
func TestViewPromptHasNoTextOverIt(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	showObject(t, s, fake, app.KindView, bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_active_users"})

	onMain(t, func() {
		p := s.Inspector
		if !appkit.IsVisible(p.viewPrompt) {
			t.Fatal("the view prompt is not visible on the Preview tab")
		}

		if over := appkit.TextsOver(p.previewHolder, p.viewPrompt); len(over) > 0 {
			t.Errorf("text printed over the view prompt: %q", over)
		}
	})

	showObject(t, s, fake, app.KindTable, bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "users"})

	onMain(t, func() {
		p := s.Inspector
		if p.ViewPromptVisible() {
			t.Error("the view prompt stayed up for a table")
		}

		p.resetPreview()

		if got := objc.GoString(objc.Msg(p.preview.EmptyView(), "stringValue")); got != previewEmptyText {
			t.Errorf("empty text after the prompt = %q, want %q", got, previewEmptyText)
		}
	})
}
