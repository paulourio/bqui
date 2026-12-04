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
	"github.com/paulourio/bqui/internal/compose"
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
		s.saveComposeModel("kiro", compose.Pick{Model: "claude-haiku-4.5"})
		wantError(t, s, "Could not save the Compose model")
	})
}

// A broken user file shows as a run shows it, the bqlang settings banner,
// once per error: coming to the front again with the same error, after
// the user dismissed it, shows nothing; a new error shows again, and so
// does the old one once the file was fixed in between.
func TestUserSettingsConfigErrorShows(t *testing.T) {
	user := filepath.Join(t.TempDir(), "config.toml")
	write := func(text string) {
		if err := os.WriteFile(user, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("")

	s := failureShell(t, nil, user)
	shown := func() bool {
		title, _, _ := s.Results.Banner.Text()

		return s.Results.Banner.Visible() && title == configProblemTitle
	}

	steps := []struct {
		text string
		want bool
	}{
		{"this is [[[ not toml\n", true},
		{"this is [[[ not toml\n", false}, // the same error, dismissed
		{"x = = 1\n", true},               // another error
		{"", false},                       // fixed
		{"x = = 1\n", true},               // broken again
	}

	for i, st := range steps {
		write(st.text)

		onMain(t, func() {
			s.Results.ClearProblem() // dismissed
			_ = s.opts.Config.Invalidate()
			s.applyUserSettings()

			if shown() != st.want {
				t.Errorf("step %d (%q): banner shown %v, want %v", i, st.text, shown(), st.want)
			}
		})
	}
}
