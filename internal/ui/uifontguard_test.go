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
		"forms_darwin.go": {Data: []byte(`package ui

import (
	th "github.com/paulourio/bqui/internal/theme"
)

func forms() {
	const local = 9.0
	a := appkit.SystemFont(local, 0, false)
	b := appkit.SystemFont(float64(11), 0, false)
	c := appkit.SystemFont(th.DefaultUIFontSize, 0, false)
	d := objc.Send[objc.ID](objc.Cls("NSFont"), "systemFontOfSize:", 11.0)
	e := appkit.SystemFont(12, 0, false) // fixed size: exempts this line only
	f := appkit.SystemFont(12, 0, false)
	g := appkit.SystemFont(th.Scaled(12, 13), 0, false)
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
		"chartdraw_darwin.go:6",
		"forms_darwin.go:9", "forms_darwin.go:10", "forms_darwin.go:11", "forms_darwin.go:12", "forms_darwin.go:14",
		"plan_darwin.go:4", "popupmenu_darwin.go:4", "usage_darwin.go:8",
	}

	got := make([]string, 0, len(found))
	for _, f := range found {
		at, _, _ := strings.Cut(f, ": ")
		got = append(got, at)
	}

	if n != 6 || strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("checked %d files, found %q; want 6 files and %q", n, found, want)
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
// left out): a SystemFont call, or an objc.Msg or objc.Send with an
// NSFont size selector, whose size is a constant expression (see
// constantExpr). n is the number of files read.
//
// It works on syntax alone, without type information, so it misses a
// size handed to a wrapper that forwards it to SystemFont, and it reads
// a parameter or variable that shadows a constant's name as that
// constant.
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

		// Constants at the top level and inside functions.
		ast.Inspect(f, func(node ast.Node) bool {
			if g, ok := node.(*ast.GenDecl); ok && g.Tok == token.CONST {
				for _, spec := range g.Specs {
					for _, id := range spec.(*ast.ValueSpec).Names {
						consts[id.Name] = true
					}
				}
			}

			return true
		})
	}

	for _, name := range names {
		f, ok := files[name]
		if !ok {
			continue
		}

		here, above := exemptLines(fset, f, srcs[name])
		scope := constScope{consts: consts, pkgs: importNames(f)}

		ast.Inspect(f, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}

			size, ok := fontSizeArg(call)
			if !ok || !scope.constantExpr(size) {
				return true
			}

			line := fset.Position(call.Pos()).Line
			if !here[line] && !above[line-1] {
				found = append(found, fmt.Sprintf("%s:%d: %s", name, line, exprText(fset, srcs[name], call)))
			}

			return true
		})
	}

	return found, n, nil
}

// fontSizeArg is the size argument of a SystemFont call or of an
// objc.Msg or objc.Send with a font selector.
func fontSizeArg(call *ast.CallExpr) (ast.Expr, bool) {
	switch callee(call.Fun) {
	case "SystemFont":
		if len(call.Args) > 0 {
			return call.Args[0], true
		}
	case "Msg", "Send":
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

// constScope is what constantExpr reads as constant in one file: the
// package's constant names (any scope) and the file's imported package
// names.
type constScope struct{ consts, pkgs map[string]bool }

// numericTypes are the conversions constantExpr sees through.
var numericTypes = map[string]bool{
	"float64": true, "float32": true, "int": true, "int64": true, "int32": true, "uint": true, "uint64": true,
}

// constantExpr reports whether e is a numeric literal, a constant of the
// package (top level or local), an exported name of an imported package
// (pkg.Name: read as a constant, since such names are almost always
// constants where a size is wanted), a numeric conversion of one, or
// arithmetic on those.
func (s constScope) constantExpr(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BasicLit:
		return x.Kind == token.INT || x.Kind == token.FLOAT
	case *ast.Ident:
		return s.consts[x.Name]
	case *ast.SelectorExpr:
		pkg, ok := x.X.(*ast.Ident)

		return ok && s.pkgs[pkg.Name] && x.Sel.IsExported()
	case *ast.CallExpr:
		fn, ok := x.Fun.(*ast.Ident)

		return ok && numericTypes[fn.Name] && len(x.Args) == 1 && s.constantExpr(x.Args[0])
	case *ast.ParenExpr:
		return s.constantExpr(x.X)
	case *ast.UnaryExpr:
		return s.constantExpr(x.X)
	case *ast.BinaryExpr:
		return s.constantExpr(x.X) && s.constantExpr(x.Y)
	}

	return false
}

// importNames are the names f's imports go by: the alias, else the
// path's last element.
func importNames(f *ast.File) map[string]bool {
	out := map[string]bool{}

	for _, spec := range f.Imports {
		if spec.Name != nil {
			out[spec.Name.Name] = true

			continue
		}

		p, err := strconv.Unquote(spec.Path.Value)
		if err == nil {
			out[path.Base(p)] = true
		}
	}

	return out
}

// exemptLines are the lines that carry the fixed-size comment (here) and
// the lines where it stands alone, which exempts the line below (above).
func exemptLines(fset *token.FileSet, f *ast.File, src []byte) (here, above map[int]bool) {
	here, above = map[int]bool{}, map[int]bool{}

	for _, g := range f.Comments {
		for _, c := range g.List {
			if !strings.HasPrefix(c.Text, fixedSizeExempt) {
				continue
			}

			pos := fset.Position(c.Pos())
			here[pos.Line] = true

			if strings.TrimSpace(string(src[pos.Offset-pos.Column+1:pos.Offset])) == "" {
				above[pos.Line] = true
			}
		}
	}

	return here, above
}

// exprText is e's source text in src, its first line only.
func exprText(fset *token.FileSet, src []byte, e ast.Expr) string {
	text := string(src[fset.Position(e.Pos()).Offset:fset.Position(e.End()).Offset])
	first, _, _ := strings.Cut(text, "\n")

	return first
}
