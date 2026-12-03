package ui

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// fixedSizeExempt is the comment that lets a font keep a constant size
// (on the call's line or the line above), followed by the reason.
const fixedSizeExempt = "// fixed size:"

// TestFontsFollowUISize fails when a font in this package or in appkit
// is made at a constant point size instead of through the interface size
// ([ui.appearance] font_size): appkit.UIFont, appkit.UISize, or a size
// read from another font or from the theme.
func TestFontsFollowUISize(t *testing.T) {
	// A test binary copied elsewhere (make vm-test) runs without the
	// sources; the host run checks them.
	if _, err := os.Stat("plan_darwin.go"); errors.Is(err, fs.ErrNotExist) {
		t.Skip("package sources not present")
	}

	var all []string

	for _, dir := range []string{".", "../appkit"} {
		found, n, err := literalFontSizes(os.DirFS(dir))
		if err != nil {
			t.Fatal(err)
		}

		if n == 0 {
			t.Fatalf("no source files checked in %s", dir)
		}

		for _, f := range found {
			all = append(all, path.Join(dir, f))
		}
	}

	for _, f := range all {
		t.Errorf("%s: a constant font size ignores [ui.appearance] font_size; use appkit.UIFont or appkit.UISize, or mark it %q with a reason", f, fixedSizeExempt)
	}
}

// TestFontGuardFindsLiteralSizes runs the guard over the four kinds of
// call it must catch, as they were written before they followed the
// interface size, and over the forms it must let through.
func TestFontGuardFindsLiteralSizes(t *testing.T) {
	t.Parallel()

	fixture := fstest.MapFS{
		"popupmenu_darwin.go": {Data: []byte(`package appkit

func MenuPopUp() {
	objc.Msg(p, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:", 11.0))
}
`)},
		"plan_darwin.go": {Data: []byte(`package ui

func draw() {
	title := appkit.SystemFont(12, appkit.WeightSemibold, false)
}
`)},
		"chartdraw_darwin.go": {Data: []byte(`package ui

const chartFontSize = 10.5

func look() {
	l.font = objc.Retain(appkit.SystemFont(chartFontSize, appkit.WeightRegular, false))
}
`)},
		"usage_darwin.go": {Data: []byte(`package ui

const (
	usageFontSize = 10.0
)

func draw() {
	font := appkit.SystemFont(usageFontSize, appkit.WeightRegular, false)
}
`)},
		"fine_darwin.go": {Data: []byte(`package ui

const small = 11.0

func fine(f objc.ID, size float64) {
	a := appkit.UIFont(12, appkit.WeightRegular, false)
	b := appkit.SystemFont(appkit.UISize(small), appkit.WeightRegular, false)
	c := objc.Msg(objc.Cls("NSFont"), "fontWithDescriptor:size:", d, objc.Send[float64](f, "pointSize"))
	e := objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:weight:", size*2, 0.3)
	g := appkit.SystemFont(small+1, 0, false) // fixed size: a test of the exemption
	// fixed size: so is this one
	h := objc.Msg(objc.Cls("NSFont"), "boldSystemFontOfSize:", small)
}
`)},
		"skip_test.go": {Data: []byte(`package ui

func x() { appkit.SystemFont(12, 0, false) }
`)},
	}

	found, n, err := literalFontSizes(fixture)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"chartdraw_darwin.go:6", "plan_darwin.go:4", "popupmenu_darwin.go:4", "usage_darwin.go:8",
	}

	got := make([]string, 0, len(found))
	for _, f := range found {
		at, _, _ := strings.Cut(f, ": ")
		got = append(got, at)
	}

	if n != 5 || strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("checked %d files, found %q; want 5 files and %q", n, found, want)
	}
}

// fontSelectors are the NSFont selectors whose argument at the given
// index (after the receiver and the selector) is a point size.
var fontSelectors = map[string]int{
	"systemFontOfSize:":                        0,
	"boldSystemFontOfSize:":                    0,
	"systemFontOfSize:weight:":                 0,
	"monospacedSystemFontOfSize:weight:":       0,
	"monospacedDigitSystemFontOfSize:weight:":  0,
	"userFixedPitchFontOfSize:":                0,
	"fontWithName:size:":                       1,
	"fontWithDescriptor:size:":                 1,
	"convertFont:toSize:":                      1,
	"labelFontOfSize:":                         0,
	"messageFontOfSize:":                       0,
	"menuFontOfSize:":                          0,
	"toolTipsFontOfSize:":                      0,
	"titleBarFontOfSize:":                      0,
	"paletteFontOfSize:":                       0,
	"controlContentFontOfSize:":                0,
	"menuBarFontOfSize:":                       0,
	"systemFontOfSize:weight:width:":           0,
	"monospacedSystemFontOfSize:weight:width:": 0,
}

// literalFontSizes lists, as "file:line: call", every font made at a
// constant size in the package in fsys (its top-level .go files, tests
// left out): a SystemFont call or an objc.Msg with an NSFont size
// selector whose size is a literal, a package constant or arithmetic on
// those. n is the number of files read.
func literalFontSizes(fsys fs.FS) (found []string, n int, err error) {
	names, err := fs.Glob(fsys, "*.go")
	if err != nil {
		return nil, 0, err
	}

	fset := token.NewFileSet()
	files := make(map[string]*ast.File, len(names))
	srcs := make(map[string][]byte, len(names))
	consts := map[string]bool{}

	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}

		src, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, n, err
		}

		f, err := parser.ParseFile(fset, name, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, n, err
		}

		files[name], srcs[name] = f, src
		n++

		for _, d := range f.Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.CONST {
				for _, spec := range g.Specs {
					for _, id := range spec.(*ast.ValueSpec).Names {
						consts[id.Name] = true
					}
				}
			}
		}
	}

	for _, name := range names {
		f, ok := files[name]
		if !ok {
			continue
		}

		exempt := exemptLines(fset, f)

		ast.Inspect(f, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}

			size, ok := fontSizeArg(call)
			if !ok || !constantExpr(size, consts) {
				return true
			}

			line := fset.Position(call.Pos()).Line
			if !exempt[line] && !exempt[line-1] {
				found = append(found, fmt.Sprintf("%s:%d: %s", name, line, exprText(fset, srcs[name], call)))
			}

			return true
		})
	}

	return found, n, nil
}

// fontSizeArg is the size argument of a SystemFont call or of an
// objc.Msg with a font selector.
func fontSizeArg(call *ast.CallExpr) (ast.Expr, bool) {
	switch callee(call.Fun) {
	case "SystemFont":
		if len(call.Args) > 0 {
			return call.Args[0], true
		}
	case "Msg":
		if len(call.Args) < 2 {
			return nil, false
		}

		lit, ok := call.Args[1].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return nil, false
		}

		sel, err := strconv.Unquote(lit.Value)
		if err != nil {
			return nil, false
		}

		if i, ok := fontSelectors[sel]; ok && 2+i < len(call.Args) {
			return call.Args[2+i], true
		}
	}

	return nil, false
}

// callee is the called function's name: f for f(...) and pkg.f(...).
func callee(fun ast.Expr) string {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.IndexExpr: // objc.Send[T]
		return callee(f.X)
	}

	return ""
}

// constantExpr reports whether e is a literal, a package constant or
// arithmetic on those.
func constantExpr(e ast.Expr, consts map[string]bool) bool {
	switch x := e.(type) {
	case *ast.BasicLit:
		return x.Kind == token.INT || x.Kind == token.FLOAT
	case *ast.Ident:
		return consts[x.Name]
	case *ast.ParenExpr:
		return constantExpr(x.X, consts)
	case *ast.UnaryExpr:
		return constantExpr(x.X, consts)
	case *ast.BinaryExpr:
		return constantExpr(x.X, consts) && constantExpr(x.Y, consts)
	}

	return false
}

// exemptLines are the lines that carry the fixed-size comment.
func exemptLines(fset *token.FileSet, f *ast.File) map[int]bool {
	out := map[int]bool{}

	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, fixedSizeExempt) {
				out[fset.Position(c.Pos()).Line] = true
			}
		}
	}

	return out
}

// exprText is e's source text in src, its first line only.
func exprText(fset *token.FileSet, src []byte, e ast.Expr) string {
	text := string(src[fset.Position(e.Pos()).Offset:fset.Position(e.End()).Offset])
	first, _, _ := strings.Cut(text, "\n")

	return first
}
