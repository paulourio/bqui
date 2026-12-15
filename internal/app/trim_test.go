package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func TestTrimTrailingSpaces(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"clean single line", "SELECT 1", "SELECT 1"},
		{"clean lf", "SELECT 1\nFROM t\n", "SELECT 1\nFROM t\n"},
		{"clean crlf", "SELECT 1\r\nFROM t\r\n", "SELECT 1\r\nFROM t\r\n"},
		{"trailing spaces no eol", "SELECT 1   ", "SELECT 1"},
		{"trailing tabs no eol", "SELECT 1\t\t", "SELECT 1"},
		{"mixed spaces and tabs lf", "SELECT 1 \t \nFROM t\t \n", "SELECT 1\nFROM t\n"},
		{"mixed spaces and tabs crlf", "SELECT 1  \r\nFROM t\t \r\n", "SELECT 1\r\nFROM t\r\n"},
		{"leading indentation kept", "  SELECT 1  \n\tFROM t\t\n", "  SELECT 1\n\tFROM t\n"},
		{"whitespace only lines become empty", "   \n\t\t\n  ", "\n\n"},
		{"only spaces", "   \t ", ""},
		{"utf8 preserved", "SELECT 'café'  \n-- 日本語\t\n", "SELECT 'café'\n-- 日本語\n"},
		{"bare cr kept", "SELECT 'a'\r", "SELECT 'a'\r"},
		{"cr then spaces", "SELECT 'a'\r  ", "SELECT 'a'\r"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TrimTrailingSpaces(tc.in); got != tc.want {
				t.Errorf("TrimTrailingSpaces(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	clean := strings.Repeat("  SELECT col_a, col_b FROM dataset.table\n", 100)
	if allocs := testing.AllocsPerRun(50, func() {
		if got := TrimTrailingSpaces(clean); got != clean {
			t.Fatalf("clean input modified")
		}
	}); allocs != 0 {
		t.Errorf("clean input allocs = %v, want 0", allocs)
	}
}

func TestTrimTrailingWhitespaceOption(t *testing.T) {
	if !TrimTrailingWhitespace(nil) {
		t.Error("default TrimTrailingWhitespace(nil) = false, want true")
	}

	defaults, warnings := EditorOptions(nil)
	if len(warnings) != 0 || defaults["bquiTrimTrailingWhitespace"] != true {
		t.Fatalf("defaults = %v, warnings %q", defaults["bquiTrimTrailingWhitespace"], warnings)
	}

	offUI := map[string]any{"editor": map[string]any{"trim_trailing_whitespace": false}}
	if TrimTrailingWhitespace(offUI) {
		t.Error("TrimTrailingWhitespace(false) = true, want false")
	}

	if opts, w := EditorOptions(offUI); len(w) != 0 || opts["bquiTrimTrailingWhitespace"] != false {
		t.Errorf("off opts = %v, warnings %q", opts["bquiTrimTrailingWhitespace"], w)
	}

	badUI := map[string]any{"editor": map[string]any{"trim_trailing_whitespace": "yes"}}
	if !TrimTrailingWhitespace(badUI) {
		t.Error("invalid value must keep default true")
	}

	if opts, w := EditorOptions(badUI); len(w) != 1 || opts["bquiTrimTrailingWhitespace"] != true {
		t.Errorf("invalid opts = %v, warnings %q", opts["bquiTrimTrailingWhitespace"], w)
	}
}

func TestWorkspaceTrimOnSave(t *testing.T) {
	dir := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(dir, "lib"), "default")
	if err != nil {
		t.Fatal(err)
	}

	w, err := OpenWorkspace(WorkspaceOptions{Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	path := w.Tab().File
	if path == "" {
		t.Fatal("expected initial library query file")
	}

	// Background autosave leaves trailing spaces as typed.
	const raw = "  SELECT 1   \n\tFROM t\t \n   \n"
	w.Edited(raw, 0, 0)

	if err = w.AutosaveNow(); err != nil {
		t.Fatalf("AutosaveNow: %v", err)
	}

	if _, body, rerr := store.ReadQuery(path); rerr != nil || !strings.Contains(body, "SELECT 1   \n") {
		t.Fatalf("AutosaveNow unexpectedly trimmed disk file: %q, err=%v", body, rerr)
	}

	if w.Tab().SQL != raw {
		t.Fatalf("AutosaveNow modified tab SQL: %q", w.Tab().SQL)
	}

	// Explicit Save trims by default and updates Tab().SQL so the tab stays clean.
	if err = w.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	const trimmed = "  SELECT 1\n\tFROM t\n\n"
	if w.Tab().SQL != trimmed {
		t.Errorf("after Save, Tab().SQL = %q, want %q", w.Tab().SQL, trimmed)
	}

	if w.Unsaved() {
		t.Error("after Save, workspace should not be Unsaved")
	}

	if _, body, rerr := store.ReadQuery(path); rerr != nil || body != "  SELECT 1\n\tFROM t\n" {
		t.Errorf("saved disk body = %q (err=%v), want %q", body, rerr, "  SELECT 1\n\tFROM t\n")
	}

	// Turning the option off preserves trailing spaces on Save and SaveAs.
	w.SetTrimTrailingWhitespace(false)
	w.Edited(raw, 0, 0)

	if err = w.Save(); err != nil {
		t.Fatalf("Save (off): %v", err)
	}

	if w.Tab().SQL != raw {
		t.Errorf("Save (off) changed Tab().SQL = %q", w.Tab().SQL)
	}

	if _, body, rerr := store.ReadQuery(path); rerr != nil || !strings.Contains(body, "SELECT 1   \n\tFROM t\t \n") {
		t.Errorf("Save (off) disk body = %q, want trailing spaces kept", body)
	}

	copyOff := filepath.Join(dir, "copy_off.sql")
	if err = w.SaveAs(copyOff, "", ""); err != nil {
		t.Fatalf("SaveAs (off): %v", err)
	}

	if _, body, rerr := store.ReadQuery(copyOff); rerr != nil || !strings.Contains(body, "SELECT 1   \n\tFROM t\t \n") {
		t.Errorf("SaveAs (off) disk body = %q, want trailing spaces kept", body)
	}

	// Re-enabling trims on SaveAs too.
	w.SetTrimTrailingWhitespace(true)
	w.Edited(raw, 0, 0)

	copyOn := filepath.Join(dir, "copy_on.sql")
	if err = w.SaveAs(copyOn, "", ""); err != nil {
		t.Fatalf("SaveAs (on): %v", err)
	}

	if w.Tab().SQL != trimmed || w.Unsaved() {
		t.Errorf("SaveAs (on) Tab().SQL = %q, Unsaved = %v", w.Tab().SQL, w.Unsaved())
	}

	if _, body, rerr := store.ReadQuery(copyOn); rerr != nil || body != "  SELECT 1\n\tFROM t\n" {
		t.Errorf("SaveAs (on) disk body = %q (err=%v)", body, rerr)
	}

	// Failed Save (read-only file) must not mutate Tab().SQL.
	ro := filepath.Join(dir, "readonly.sql")
	if err = os.WriteFile(ro, []byte("SELECT 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err = w.Open(ro); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 2   \n", 0, 0)

	if err = os.Chmod(ro, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o600) })

	if err = w.Save(); err == nil {
		t.Fatal("Save on read-only file succeeded, want error")
	}

	if w.Tab().SQL != "SELECT 2   \n" {
		t.Errorf("failed Save mutated Tab().SQL to %q", w.Tab().SQL)
	}

	// Draft materialization: Materialize (first edit) does not trim; MaterializeSave trims.
	ref := bq.JobRef{Project: "p", Location: "US", JobID: "job_trim_1"}
	if err = w.OpenDraft(ref, "", "SELECT 3   \n", time.Now()); err != nil {
		t.Fatalf("OpenDraft: %v", err)
	}

	q1, err := w.Materialize("", time.Now())
	if err != nil {
		t.Fatalf("Materialize: %v", err)
	}

	if _, body, rerr := store.ReadQuery(q1.Path); rerr != nil || body != "SELECT 3   \n" {
		t.Errorf("Materialize trimmed draft: %q (err=%v)", body, rerr)
	}

	ref2 := bq.JobRef{Project: "p", Location: "US", JobID: "job_trim_2"}
	if err = w.OpenDraft(ref2, "", "SELECT 4   \n", time.Now()); err != nil {
		t.Fatalf("OpenDraft 2: %v", err)
	}

	q2, err := w.MaterializeSave("", time.Now())
	if err != nil {
		t.Fatalf("MaterializeSave: %v", err)
	}

	if w.Tab().SQL != "SELECT 4\n" {
		t.Errorf("MaterializeSave Tab().SQL = %q, want %q", w.Tab().SQL, "SELECT 4\n")
	}

	if _, body, rerr := store.ReadQuery(q2.Path); rerr != nil || body != "SELECT 4\n" {
		t.Errorf("MaterializeSave disk body = %q (err=%v), want %q", body, rerr, "SELECT 4\n")
	}
}
