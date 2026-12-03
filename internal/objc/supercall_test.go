package objc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/fsbound"
)

// TestNoDynamicSuperCalls fails when Go source calls purego's SendSuper
// (the ID method or the generic function). It looks up the superclass of
// the receiver's dynamic class, so an override on a Go class re-enters
// itself once AppKit or KVO isa-swizzles the instance: the grid table's
// mouseDown: overflowed the stack that way on a user's Mac. Overrides call
// SendSuperOf with the class whose implementation runs. It runs on every
// OS, so the host tests catch a new call before any darwin build.
func TestNoDynamicSuperCalls(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		// A test binary copied away from the source tree (make vm-test).
		t.Skip("source tree not found: the host run checks it")
	}

	fset := token.NewFileSet()

	var bad []string

	truncated, err := fsbound.Walk(root, fsbound.Limits{MaxEntries: 20_000, MaxDepth: 12}, func(path string, d fs.DirEntry) error {
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}

		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}

		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "SendSuper" {
				bad = append(bad, fset.Position(sel.Sel.Pos()).String())
			}

			return true
		})

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if truncated {
		t.Fatal("source walk truncated: raise the limits in TestNoDynamicSuperCalls")
	}

	for _, at := range bad {
		t.Errorf("%s: SendSuper follows the dynamic class and recurses under KVO; use objc.SendSuperOf", at)
	}
}
