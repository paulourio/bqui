package logs

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFileLogKeepsDebugOnlyWhenVerbose: a debug record, such as Compose's
// prompt with the user's SQL, reaches bqui.log only on a --verbose run;
// info records reach it either way.
func TestFileLogKeepsDebugOnlyWhenVerbose(t *testing.T) {
	const secretSQL = "SELECT ssn_marker_998877 FROM prod.customers"

	for _, verbose := range []bool{false, true} {
		keepDefault(t)

		dir := filepath.Join(t.TempDir(), "Logs", "bqui")

		devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}

		closeFn, err := setup(dir, Options{Verbose: verbose}, devNull)
		if err != nil {
			t.Fatal(err)
		}

		slog.Default().DebugContext(context.Background(), "compose: prompt", "agent", "codex", "text", secretSQL)
		slog.Default().Info("info marker")
		closeFn()
		_ = devNull.Close()

		raw, err := os.ReadFile(filepath.Join(dir, logName))
		if err != nil {
			t.Fatal(err)
		}

		file := string(raw)
		if strings.Contains(file, secretSQL) != verbose || !strings.Contains(file, "info marker") {
			t.Errorf("verbose=%v: debug SQL in file = %v, info kept = %v", verbose,
				strings.Contains(file, secretSQL), strings.Contains(file, "info marker"))
		}
	}
}
