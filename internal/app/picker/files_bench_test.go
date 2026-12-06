package picker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

// fileFixture is intentionally independent of the user's library. Setting
// BQUI_PICKER_FIXTURE shares a prepared synthetic library with Telescope.
func fileFixture(t testing.TB) *store.Library {
	t.Helper()
	if root := os.Getenv("BQUI_PICKER_FIXTURE"); root != "" {
		return &store.Library{Root: root}
	}
	lib := &store.Library{Root: t.TempDir()}
	for book := range 8 {
		dir := filepath.Join(lib.Root, fmt.Sprintf("synthetic-book-%02d", book))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := range 128 {
			name := fmt.Sprintf("synthetic-query-%03d.sql", i)
			body := "/* bqui\ntitle = \"marker in header\"\n*/\nSELECT 1\n"
			if i == 127 {
				name = "synthetic-target.sql"
				body += "-- synthetic_marker\n"
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return lib
}

func fileList(ctx context.Context, lib *store.Library, tool string) ([]string, error) {
	var paths []string
	if tool == "go" {
		_, err := lib.WalkPickerQueries(ctx, func(q store.Query) { paths = append(paths, q.Path) })
		return paths, err
	}
	var args []string
	switch tool {
	case "rg":
		args = []string{"--no-config", "--files", "--no-ignore", "--follow", "--max-depth", "2", "-0", "-g", "*.sql"}
	case "fd":
		args = []string{"--no-ignore", "--case-sensitive", "--glob", "--max-depth", "2", "--type", "f", "--type", "l", "-0", "*.sql"}
	default:
		return nil, fmt.Errorf("unknown file tool %q", tool)
	}
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Dir = lib.Root
	raw, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	dirs := map[string]bool{}
	for name := range strings.SplitSeq(string(raw), "\x00") {
		name = filepath.Clean(name)
		book, base, ok := strings.Cut(name, string(filepath.Separator))
		if !ok || strings.ContainsRune(base, filepath.Separator) || strings.HasPrefix(book, ".") || strings.HasPrefix(base, ".") {
			continue
		}
		eligible, checked := dirs[book]
		if !checked {
			info, e := os.Lstat(filepath.Join(lib.Root, book))
			eligible = e == nil && info.IsDir()
			dirs[book] = eligible
		}
		if !eligible {
			continue
		}
		path := filepath.Join(lib.Root, name)
		info, e := os.Stat(path)
		if e == nil && info.Mode().IsRegular() {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

type fileMatch struct {
	path             string
	line, start, end int
}

func scanFiles(ctx context.Context, paths []string, m matcher, tool string) ([]fileMatch, error) {
	if tool == "rg" {
		// rg narrows the fixture to likely files. Go verifies the eligible body,
		// regex semantics and byte ranges after removing the workbook header.
		args := []string{"--no-config", "--text", "--files-with-matches", "--null", "-i"}
		if !m.Regex {
			args = append(args, "-F")
		}
		args = append(args, "-e", m.Prompt, "--")
		found := make([]string, 0)
		// Keep each invocation within a conservative macOS argument budget.
		for len(paths) > 0 {
			n, bytes := 1, len(paths[0])+1
			for n < len(paths) && bytes+len(paths[n])+1 < 120<<10 {
				bytes += len(paths[n]) + 1
				n++
			}
			batch := paths[:n]
			paths = paths[n:]
			cmd := exec.CommandContext(ctx, "rg", append(slices.Clone(args), batch...)...)
			raw, err := cmd.Output()
			var code *exec.ExitError
			if err != nil && (!errors.As(err, &code) || code.ExitCode() != 1) {
				return nil, err
			}
			for name := range strings.SplitSeq(string(raw), "\x00") {
				if name != "" {
					found = append(found, name)
				}
			}
		}
		paths = found
	}
	var hits []fileMatch
	for _, path := range paths {
		body, _, err := store.PickerQuery(ctx, path, store.MaxQueryBytes)
		if err != nil {
			return nil, err
		}
		if h, ok := m.contentMatch(ctx, body, Hit{}); ok {
			hits = append(hits, fileMatch{path, h.Line, h.Start, h.End})
		}
	}
	return hits, nil
}

func TestFileToolParity(t *testing.T) {
	lib := fileFixture(t)
	if os.Getenv("BQUI_PICKER_FIXTURE") == "" {
		dir := filepath.Join(lib.Root, "synthetic-book-00")
		for _, n := range []string{".hidden.sql", "ignored.SQL", ".gitignore", "nested.txt"} {
			if err := os.WriteFile(filepath.Join(dir, n), []byte("*.sql\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink("synthetic-target.sql", filepath.Join(dir, "linked.sql")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir, filepath.Join(lib.Root, "linked-book")); err != nil {
			t.Fatal(err)
		}
	}
	want, err := fileList(t.Context(), lib, "go")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	for _, tool := range []string{"rg", "fd"} {
		t.Run(tool, func(t *testing.T) {
			if _, e := exec.LookPath(tool); e != nil {
				t.Skip(e)
			}
			got, e := fileList(t.Context(), lib, tool)
			if e != nil {
				t.Fatal(e)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("file list differs: %d vs %d", len(got), len(want))
			}
			if tool != "rg" {
				return
			}
			for _, r := range []Request{{Prompt: "marker", Mode: SQL}, {Prompt: "synthetic_m.rker", Mode: SQL, Regex: true}, {Prompt: "absent", Mode: SQL}} {
				m, e := compile(r)
				if e != nil {
					t.Fatal(e)
				}
				a, e := scanFiles(t.Context(), want, m, "go")
				if e != nil {
					t.Fatal(e)
				}
				b, e := scanFiles(t.Context(), want, m, tool)
				if e != nil {
					t.Fatal(e)
				}
				order := func(x, y fileMatch) int { return strings.Compare(x.path, y.path) }
				slices.SortFunc(a, order)
				slices.SortFunc(b, order)
				if !slices.Equal(a, b) {
					t.Fatalf("match locations differ for %q", r.Prompt)
				}
			}
		})
	}
}

func BenchmarkFileSearch(b *testing.B) {
	lib := fileFixture(b)
	paths, err := fileList(b.Context(), lib, "go")
	if err != nil {
		b.Fatal(err)
	}
	for _, tool := range []string{"go", "rg", "fd"} {
		if tool != "go" {
			if _, e := exec.LookPath(tool); e != nil {
				continue
			}
		}
		b.Run("names/"+tool, func(b *testing.B) {
			for b.Loop() {
				if _, e := fileList(b.Context(), lib, tool); e != nil {
					b.Fatal(e)
				}
			}
		})
		if tool == "fd" {
			continue
		}
		for _, q := range []string{"synthetic_marker", "SELECT", "absent"} {
			m, e := compile(Request{Prompt: q, Mode: SQL})
			if e != nil {
				b.Fatal(e)
			}
			b.Run(q+"/"+tool, func(b *testing.B) {
				for b.Loop() {
					if _, err := scanFiles(b.Context(), paths, m, tool); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkPickerRequests measures a completed session request, including
// discovery, result delivery and sorting. Only workbook queries are enabled.
func BenchmarkPickerRequests(b *testing.B) {
	lib := fileFixture(b)
	db, err := store.Open(filepath.Join(b.TempDir(), "synthetic.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	paths, err := fileList(b.Context(), lib, "go")
	if err != nil || len(paths) == 0 {
		b.Fatalf("empty fixture: %v", err)
	}
	slices.Sort(paths)
	if err = db.SaveTab(b.Context(), store.Tab{ID: app.DefaultTabID, File: paths[0]}); err != nil {
		b.Fatal(err)
	}
	workspace, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib})
	if err != nil {
		b.Fatal(err)
	}
	defer workspace.Flush()
	for _, tc := range []struct {
		name   string
		mode   Mode
		prompt string
	}{
		{"name", Names, "stgt"}, {"content", SQL, "synthetic_marker"}, {"absent", SQL, "synthetic_absent_marker"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			updates := make(chan Update, 64)
			session := New(Options{Workspace: workspace}, func(u Update) { updates <- u })
			defer func() { session.Close(); <-session.Done() }()
			request := func(prompt string) {
				gen := session.Search(Request{Mode: tc.mode, Sources: Queries, Prompt: prompt})
				for u := range updates {
					if u.Generation == gen && u.Done {
						if prompt != "" && ((len(u.Hits) == 0) != (tc.name == "absent")) {
							b.Fatalf("unexpected results: %v", u)
						}
						return
					}
				}
			}
			request("")
			for b.Loop() {
				request(tc.prompt)
			}
		})
	}
}
