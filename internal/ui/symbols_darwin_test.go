//go:build darwin

package ui

import (
	"embed"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// sources holds this package's code: the test binary runs in the VM
// without the source tree.
//
//go:embed *_darwin.go
var sources embed.FS

// TestSymbolsResolve checks that every SF Symbols name the UI uses exists
// on this macOS. An unknown name yields a nil image, which AppKit shows
// as a blank gap beside the title, so a typo would otherwise go unseen.
func TestSymbolsResolve(t *testing.T) {
	names := symbolLiterals(t)
	if len(names) < 50 {
		t.Fatalf("found only %d symbol names; the source scan is broken", len(names))
	}

	onMain(t, func() {
		for _, n := range names {
			if appkit.SymbolImage(n.name, n.name) == objc.Nil {
				t.Errorf("%s: SF Symbol %q does not exist", n.pos, n.name)
			}
		}
	})

	// Negative control: an unknown name must not resolve.
	onMain(t, func() {
		if appkit.SymbolImage("bqui.no.such.symbol", "") != objc.Nil {
			t.Error("unknown symbol resolved; the check above proves nothing")
		}
	})
}

type symbolUse struct{ name, pos string }

// symbolLiterals collects string literals the UI passes as symbol names:
// Symbol fields, SymbolImage and MirroredSymbolImage arguments, values
// assigned to *symbol variables, and returns of *Symbol functions.
func symbolLiterals(t *testing.T) []symbolUse {
	t.Helper()

	fset := token.NewFileSet()
	seen := map[string]symbolUse{}
	add := func(e ast.Expr) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return
		}

		s, err := strconv.Unquote(lit.Value)
		if err != nil || s == "" {
			return
		}

		if _, dup := seen[s]; !dup {
			seen[s] = symbolUse{name: s, pos: fset.Position(lit.Pos()).String()}
		}
	}
	isSymbolName := func(id string) bool { return strings.HasSuffix(strings.ToLower(id), "symbol") }

	err := fs.WalkDir(sources, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		src, err := sources.ReadFile(path)
		if err != nil {
			return err
		}

		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}

		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.KeyValueExpr:
				if k, ok := n.Key.(*ast.Ident); ok && k.Name == "Symbol" {
					add(n.Value)
				}
			case *ast.CallExpr:
				if sel, ok := n.Fun.(*ast.SelectorExpr); ok && len(n.Args) > 0 &&
					(sel.Sel.Name == "SymbolImage" || sel.Sel.Name == "MirroredSymbolImage") {
					add(n.Args[0])
				}
			case *ast.AssignStmt:
				for i, l := range n.Lhs {
					if id, ok := l.(*ast.Ident); ok && isSymbolName(id.Name) && i < len(n.Rhs) {
						add(n.Rhs[i])
					}
				}
			case *ast.FuncDecl:
				if isSymbolName(n.Name.Name) && n.Body != nil {
					ast.Inspect(n.Body, func(m ast.Node) bool {
						if r, ok := m.(*ast.ReturnStmt); ok {
							for _, e := range r.Results {
								add(e)
							}
						}

						return true
					})
				}
			}

			return true
		})

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	out := make([]symbolUse, 0, len(seen))
	for _, u := range seen {
		out = append(out, u)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })

	return out
}
