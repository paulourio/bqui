//go:build darwin

package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// cancelFails is a jobs backend whose CancelJob always fails.
type cancelFails struct{ *app.FakeBackend }

func (cancelFails) CancelJob(context.Context, bq.JobRef) error {
	return errors.New("job is already done")
}

// failureShell is a Shell over the fake backend, with jobs from jobs and
// the bqlang user file at userPath.
func failureShell(t *testing.T, jobs app.JobsBackend, userPath string) *Shell {
	t.Helper()

	fake := &app.FakeBackend{}

	loader, err := bqconfig.NewLoader("", bqconfig.WithHome(t.TempDir()), bqconfig.WithUserConfig(userPath))
	if err != nil {
		t.Fatal(err)
	}

	if jobs == nil {
		jobs = fake
	}

	var s *Shell

	onMain(t, func() {
		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          jobs,
			Config:        loader,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: "bqui-test"},
		})
	})

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { onMain(t, func() { objc.Msg(s.Window, "close") }) })

	return s
}

// wantError fails unless the bar shows an error starting with prefix and
// the results banner is open.
func wantError(t *testing.T, s *Shell, prefix string) {
	t.Helper()

	m := s.Message()
	if m.Level != app.StatusError || !strings.HasPrefix(m.Text, prefix) {
		t.Errorf("bar shows %+v, want an error starting %q", m, prefix)
	}

	if !s.Results.Banner.Visible() {
		t.Error("the error did not open the results banner")
	}
}

// A failed cancel shows as an error, not as an info message.
func TestCancelJobFailureIsError(t *testing.T) {
	s := failureShell(t, cancelFails{&app.FakeBackend{}}, filepath.Join(t.TempDir(), "config.toml"))

	onMain(t, func() { s.CancelJob(bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_x"}) })

	waitMain(t, "the cancel failure", func() bool { return s.Message().Level == app.StatusError })
	onMain(t, func() { wantError(t, s, "Cancel failed: job is already done") })
}

// Failing to create the bqlang user file or keybindings.json shows as an
// error.
func TestOpenUserConfigFailureIsError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// A path under a regular file cannot be created (ENOTDIR).
	s := failureShell(t, nil, filepath.Join(file, "bqlang", "config.toml"))

	onMain(t, func() {
		s.OpenUserConfig()
		wantError(t, s, "Could not create the bqlang user file")

		s.status("Layout reset.")
		s.OpenKeybindings()
		wantError(t, s, "Could not create the keyboard shortcuts file")

		s.status("Layout reset.")
		s.SetComposeAgent("kiro")
		wantError(t, s, "Could not set the Compose agent")

		s.status("Layout reset.")
		s.saveComposeModel("kiro", "claude-haiku-4.5")
		wantError(t, s, "Could not save the Compose model")
	})
}

// A broken user file shows as a run shows it: the bqlang settings banner.
func TestUserSettingsConfigErrorShows(t *testing.T) {
	user := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(user, []byte("this is [[[ not toml\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := failureShell(t, nil, user)

	onMain(t, func() {
		s.status("Layout reset.")
		s.applyUserSettings()

		title, _, _ := s.Results.Banner.Text()
		if !s.Results.Banner.Visible() || title != configProblemTitle {
			t.Errorf("banner %v %q, want %q", s.Results.Banner.Visible(), title, configProblemTitle)
		}
	})
}
