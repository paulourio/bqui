package app

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// excelFiles writes n workbooks, the oldest first, an hour apart.
func excelFiles(t *testing.T, dir string, n int) {
	t.Helper()

	start := time.Now().Add(-time.Duration(n+1) * time.Hour)

	for i := range n {
		path := filepath.Join(dir, "job"+strconv.Itoa(i)+".xlsx")
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}

		mod := start.Add(time.Duration(i) * time.Hour)
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
}

func listNames(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}

	return names
}

func TestExcelFileKeepsTheNewest(t *testing.T) {
	// Just under the bound: ExcelKeep-1 workbooks, all kept, as the new
	// one makes ExcelKeep.
	under := t.TempDir()
	excelFiles(t, under, ExcelKeep-1)

	if _, err := ExcelFile(under, "new", false); err != nil {
		t.Fatal(err)
	}

	if got := len(listNames(t, under)); got != ExcelKeep-1 {
		t.Errorf("under the bound: %d files left, want %d", got, ExcelKeep-1)
	}

	// Past the bound: the oldest go, other files stay.
	dir := t.TempDir()
	excelFiles(t, dir, ExcelKeep+5)

	other := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	path, err := ExcelFile(dir, "new", false)
	if err != nil {
		t.Fatal(err)
	}

	if path != filepath.Join(dir, "new.xlsx") {
		t.Errorf("path = %q", path)
	}

	names := listNames(t, dir)
	if len(names) != ExcelKeep || !slices.Contains(names, "notes.txt") {
		t.Fatalf("%d files left (%q), want %d workbooks and notes.txt", len(names), names, ExcelKeep-1)
	}

	for i := range 6 { // job0..job5 were the oldest
		if slices.Contains(names, "job"+strconv.Itoa(i)+".xlsx") {
			t.Errorf("job%d.xlsx, among the oldest, was kept", i)
		}
	}

	if !slices.Contains(names, "job6.xlsx") || !slices.Contains(names, "job24.xlsx") {
		t.Errorf("newest workbooks deleted: %q", names)
	}
}

func TestExcelFileNames(t *testing.T) {
	dir := t.TempDir()

	if p, _ := ExcelFile(dir, "bquxjob_1", true); filepath.Base(p) != "bquxjob_1 formatted.xlsx" {
		t.Errorf("formatted = %q", p)
	}

	// A taken name gets the next number: Excel opens one workbook per
	// file name.
	for _, n := range []string{"bquxjob_1.xlsx", "bquxjob_1 2.xlsx"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if p, _ := ExcelFile(dir, "bquxjob_1", false); filepath.Base(p) != "bquxjob_1 3.xlsx" {
		t.Errorf("taken = %q", p)
	}

	for in, want := range map[string]string{
		"":                      "results",
		"proj:US.job":           "proj_US.job",
		"../../etc/passwd":      "_.._etc_passwd",
		"..":                    "results",
		strings.Repeat("é", 80): strings.Repeat("é", excelNameMax/2),
	} {
		if got := excelName(in); got != want {
			t.Errorf("excelName(%q) = %q, want %q", in, got, want)
		}
	}

	if _, err := ExcelFile("", "x", false); err == nil {
		t.Error("no folder gave no error")
	}
}

func TestExcelFileStalePartials(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "a.xlsx"+partialSuffix)
	fresh := filepath.Join(dir, "b.xlsx"+partialSuffix)

	for _, p := range []string{stale, fresh} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	old := time.Now().Add(-excelStalePartial - time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	if _, err := ExcelFile(dir, "x", false); err != nil {
		t.Fatal(err)
	}

	if names := listNames(t, dir); !slices.Equal(names, []string{"b.xlsx" + partialSuffix}) {
		t.Errorf("left %q, want only the fresh partial (an export may still write it)", names)
	}
}
