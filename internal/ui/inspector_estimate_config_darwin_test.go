//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// When the bqlang settings make the preview's request fail, the view
// prompt's estimate line says so, in the run path's words, and no
// estimate runs. It used to estimate under a request without the byte
// limit (MaxBytesBilled 0), so it warned about nothing. A valid limit
// estimates again (control).
func TestViewEstimateShowsTheConfigError(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	writeUser := func(text string) {
		path := s.opts.Config.UserConfigPath()
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Error(err)
		}

		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Error(err)
		}

		s.applyUserSettings()
	}

	var reqErr error

	onMain(t, func() {
		writeUser("[cost\nmax_bytes_billed = \"1 MB\"\n") // not TOML
		_, reqErr = s.previewRequest("")
	})

	if reqErr == nil {
		t.Fatal("a user file that is not TOML did not fail the preview request")
	}

	view := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_active_users"}
	showObject(t, s, fake, app.KindView, view)

	want := configEstimateText(reqErr)
	if !strings.HasPrefix(want, configProblemTitle) {
		t.Fatalf("estimate text %q does not start with %q", want, configProblemTitle)
	}

	waitPreview(t, "the config error", func() bool { _, _, e, _ := s.Inspector.ViewPromptTexts(); return e == want })

	time.Sleep(300 * time.Millisecond) // an estimate would have replaced it by now

	onMain(t, func() {
		if _, _, e, _ := s.Inspector.ViewPromptTexts(); e != want {
			t.Errorf("estimate line %q, want it to keep %q", e, want)
		}

		writeUser("[cost]\nmax_bytes_billed = \"1 MB\"\n")
		s.Inspector.startEstimate()
	})

	wantEstimate := app.EstimateText(app.PreviewPlan{Bytes: app.FakeDryRunBytes}, 1_000_000, nil)
	waitPreview(t, "the estimate under a valid limit", func() bool { _, _, e, _ := s.Inspector.ViewPromptTexts(); return e == wantEstimate })
}
