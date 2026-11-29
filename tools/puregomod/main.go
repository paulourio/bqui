// Command puregomod writes a go.mod for `go build -modfile` that compiles
// github.com/goccy/googlesqlwasm2go (the GoogleSQL analyzer behind bqlang)
// from its pure-Go sources on amd64 and arm64.
//
// The module ships each package twice: prebuilt assembly for amd64 and arm64,
// and pure Go selected by `-tags purego`. The Go compiler's build of the pure
// sources is smaller and faster than the shipped assembly, whose functions use
// the stack-based ABI0 and are never inlined. The purego tag is global,
// though, and would also drop the assembly of crypto/aes, crypto/sha256 and
// other packages that TLS relies on. An overlay cannot apply it to one module
// either: go refuses overlays of files in the module cache.
//
// So the tool makes a local copy of the module in which files the tag
// excludes are left out, files it selects have their //go:build line blanked
// (line numbers stay), and all other files are hard links (or copies) of the
// originals. The generated go.mod is the project's own plus a replace
// directive for that copy, and go.sum is copied next to it. The project's
// go.mod is never modified.
//
// The tool fails when no file references the tag, or when a constraint
// depends on more than purego and the architecture, so a layout change
// upstream stops the build instead of silently shipping the assembly.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"go/build/constraint"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// archs are the architectures the module ships assembly for.
var archs = []string{"amd64", "arm64"}

const tag = "purego"

func main() {
	mod := flag.String("mod", "", "directory of the googlesqlwasm2go module (go list -m -f '{{.Dir}}')")
	gomod := flag.String("gomod", "go.mod", "the project's go.mod; go.sum is read from the same directory")
	out := flag.String("o", "", "output directory, relative to the project root; go.mod, go.sum and the module copy go here")
	flag.Parse()
	if *mod == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "puregomod: -mod and -o are required")
		os.Exit(2)
	}
	if err := run(*mod, *gomod, *out); err != nil {
		fmt.Fprintln(os.Stderr, "puregomod:", err)
		os.Exit(1)
	}
}

func run(mod, gomod, out string) error {
	if filepath.IsAbs(out) {
		// The replace path is stored in the binary's build info; a relative
		// one keeps machine paths out of it.
		return fmt.Errorf("-o %s: want a path relative to the project root", out)
	}
	modPath, err := modulePath(filepath.Join(mod, "go.mod"))
	if err != nil {
		return err
	}
	// The module directory name carries its version, so a copy of another
	// version never collides and an existing copy is reused as is.
	copyDir := filepath.Join(out, filepath.Base(mod))
	_, err = os.Stat(copyDir)
	if errors.Is(err, os.ErrNotExist) {
		err = buildCopy(mod, copyDir)
	}
	if err != nil {
		return err
	}
	main, err := os.ReadFile(gomod)
	if err != nil {
		return err
	}
	// go resolves a relative replace path against the main module's root,
	// where make runs, not against the -modfile's directory.
	rel := "./" + filepath.ToSlash(copyDir)
	text := fmt.Sprintf("%s\n// Added by tools/puregomod: build %s from pure Go.\nreplace %s => %s\n",
		strings.TrimRight(string(main), "\n")+"\n", modPath, modPath, rel)
	if err = writeAtomic(filepath.Join(out, "go.mod"), strings.NewReader(text)); err != nil {
		return err
	}
	sum, err := os.Open(filepath.Join(filepath.Dir(gomod), "go.sum"))
	if err != nil {
		return err
	}
	defer sum.Close()
	return writeAtomic(filepath.Join(out, "go.sum"), sum)
}

// modulePath reads the module directive of a go.mod.
func modulePath(gomod string) (string, error) {
	data, err := os.ReadFile(gomod)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(data)) {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
			return f[1], nil
		}
	}
	return "", fmt.Errorf("%s: no module directive", gomod)
}

// buildCopy writes the pure-Go copy of mod into a temporary sibling of dst
// and renames it into place, so an interrupted run never leaves a partial
// copy that later runs would reuse.
func buildCopy(mod, dst string) (err error) {
	if err = os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), filepath.Base(dst)+".tmp*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// tmp is the directory MkdirTemp just created, never a path
			// built from input.
			_ = os.RemoveAll(tmp)
		}
	}()
	files, err := moduleFiles(mod)
	if err != nil {
		return err
	}
	rewritten := 0
	for _, rel := range files {
		changed, err := copyFile(filepath.Join(mod, rel), filepath.Join(tmp, rel))
		if err != nil {
			return err
		}
		if changed {
			rewritten++
		}
	}
	if rewritten == 0 {
		return fmt.Errorf("no file in %s references the %s tag; the module layout changed", mod, tag)
	}
	return os.Rename(tmp, dst)
}

// copyFile puts the pure-Go version of src at dst: left out when purego
// excludes it, with its constraint blanked when purego selects it, and
// linked as is when its constraint does not involve purego. It reports
// whether the constraint involved purego.
func copyFile(src, dst string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return false, err
	}
	line, expr := 0, constraint.Expr(nil)
	if ext := filepath.Ext(src); ext == ".go" || ext == ".s" {
		var err error
		if line, expr, err = buildLine(src); err != nil {
			return false, err
		}
	}
	if expr == nil || !mentions(expr, tag) {
		return false, linkOrCopy(src, dst)
	}
	keep, err := selected(expr)
	if err != nil {
		return true, fmt.Errorf("%s: %w", src, err)
	}
	if !keep {
		return true, nil
	}
	return true, writeStripped(src, dst, line)
}

// moduleFiles lists the regular files of the module root and of its direct
// subdirectories (base, p0..pN), relative to mod; the module has no deeper
// packages. Directories the go tool ignores (names starting with "." or "_",
// such as .github) are skipped. Anything else (a deeper tree, a symlink) is
// an error rather than a silent omission.
func moduleFiles(mod string) ([]string, error) {
	var files []string
	top, err := os.ReadDir(mod)
	if err != nil {
		return nil, err
	}
	for _, e := range top {
		switch {
		case e.IsDir() && (strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_")):
			continue
		case e.Type().IsRegular():
			files = append(files, e.Name())
		case e.IsDir():
			sub, err := os.ReadDir(filepath.Join(mod, e.Name()))
			if err != nil {
				return nil, err
			}
			for _, f := range sub {
				if !f.Type().IsRegular() {
					return nil, fmt.Errorf("%s: unexpected entry %s", mod, filepath.Join(e.Name(), f.Name()))
				}
				files = append(files, filepath.Join(e.Name(), f.Name()))
			}
		default:
			return nil, fmt.Errorf("%s: unexpected entry %s", mod, e.Name())
		}
	}
	return files, nil
}

// buildLine returns the 1-based line number and expression of the file's
// //go:build constraint, or 0 and nil when it has none. Constraints sit in
// the header, before the first line that is neither blank nor a comment, so
// only the header is read.
func buildLine(path string) (int, constraint.Expr, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		text := strings.TrimSpace(sc.Text())
		switch {
		case constraint.IsGoBuild(text):
			expr, err := constraint.Parse(text)
			if err != nil {
				return 0, nil, fmt.Errorf("%s:%d: %w", path, n, err)
			}
			return n, expr, nil
		case text == "" || strings.HasPrefix(text, "//"):
			continue
		default:
			return 0, nil, nil
		}
	}
	return 0, nil, sc.Err()
}

func mentions(expr constraint.Expr, name string) bool {
	found := false
	expr.Eval(func(t string) bool {
		found = found || t == name
		return false
	})
	return found
}

// selected reports whether -tags purego builds the file on every arch in
// archs. A constraint whose result differs between them, or that names a
// tag other than purego and the arches, is an error.
func selected(expr constraint.Expr) (bool, error) {
	var results []bool
	for _, arch := range archs {
		var unknown string
		ok := expr.Eval(func(t string) bool {
			if t != tag && !slices.Contains(archs, t) {
				unknown = t
			}
			return t == tag || t == arch
		})
		if unknown != "" {
			return false, fmt.Errorf("constraint %q depends on tag %q", expr, unknown)
		}
		results = append(results, ok)
	}
	for _, r := range results[1:] {
		if r != results[0] {
			return false, fmt.Errorf("constraint %q differs between %v under %s", expr, archs, tag)
		}
	}
	return results[0], nil
}

// linkOrCopy hard-links src to dst, copying when the two sit on different
// file systems. Module cache files are read-only and never change, so a
// shared inode is safe.
func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeAtomic(dst, in)
}

// writeStripped copies src to dst with line number line blanked.
func writeStripped(src, dst string, line int) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	r := bufio.NewReader(in)
	var head strings.Builder
	for n := 1; n <= line; n++ {
		text, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("%s: header ends before line %d: %w", src, line, err)
		}
		if n == line {
			text = "\n"
		}
		head.WriteString(text)
	}
	return writeAtomic(dst, io.MultiReader(strings.NewReader(head.String()), r))
}

// writeAtomic writes path through a temporary file in the same directory,
// so an interrupted run never leaves a truncated file behind.
func writeAtomic(path string, r io.Reader) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(tmp, 1<<20)
	_, err = io.Copy(bw, r)
	if err == nil {
		err = bw.Flush()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
