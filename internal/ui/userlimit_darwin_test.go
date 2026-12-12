//go:build darwin

package ui

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// userFileLoader is a config loader whose user file is a fresh file in the
// test's folder, so a test can set limits without touching the real file.
func userFileLoader(t *testing.T) *bqconfig.Loader {
	t.Helper()

	path := filepath.Join(t.TempDir(), "bqlang", bqconfig.FileName)

	l, err := bqconfig.NewLoader("", bqconfig.WithHome(t.TempDir()), bqconfig.WithUserConfig(path))
	if err != nil {
		t.Fatal(err)
	}

	return l
}

// setUserByteLimit writes [cost] max_bytes_billed into the shell's user file
// and rereads it, as coming to the front does. The caller holds the main
// thread.
func setUserByteLimit(t *testing.T, s *Shell, value string) {
	t.Helper()

	if err := app.SetUserKeys(s.opts.Config.UserConfigPath(), "cost", []app.UserKey{{Name: "max_bytes_billed", Value: value}}); err != nil {
		t.Fatal(err)
	}

	s.applyUserSettings()
}

// TestEditorRunObeysDirectiveByteLimit runs statement 2 of a document whose
// header sets -- bqlang: cost.max_bytes_billed: the run carries that
// limit, so the fake's 10 MiB job fails it. The same document without the
// directive runs.
func TestEditorRunObeysDirectiveByteLimit(t *testing.T) {
	const stmt = "SELECT order_id FROM orders LIMIT 5;"

	for _, c := range []struct {
		name, header string
		fails        bool
	}{
		{"directive", "-- bqlang: cost.max_bytes_billed = \"1 MB\"\n", true},
		{"no directive", "-- orders\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := c.header + "\nSELECT 1;\n\n" + stmt + "\n"
			s, _, _ := newLibraryShellWith(t, func(o *Options) { o.Config = userFileLoader(t) }, doc)
			defer onMain(t, func() { objc.Msg(s.Window, "close") })

			var run *app.Run

			onMain(t, func() {
				s.runFromEditor(RunRequest{Doc: s.Workspace.DocKey(), SQL: stmt, Text: doc, Origin: app.RunOrigin{Line: 4}})
				run = s.Results.Current()
			})

			if run == nil {
				t.Fatal("the run did not start")
			}

			select {
			case <-run.Done():
			case <-time.After(20 * time.Second):
				t.Fatal("the run did not finish")
			}

			snap := run.Snapshot()

			var qerr *bq.QueryError

			failed := errors.As(snap.Err, &qerr) && qerr.Reason == "bytesBilledLimitExceeded"
			if failed != c.fails || (!c.fails && snap.State != app.RunDone) {
				t.Fatalf("state %v, err %v; want the byte limit to fail it: %v", snap.State, snap.Err, c.fails)
			}
		})
	}
}
