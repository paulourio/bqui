package help

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/paulourio/bqui"
)

var (
	hrefRE      = regexp.MustCompile(`href="([^"]*)"`)
	tableRuleRE = regexp.MustCompile(`(?m)^\|(\s*:?-+:?\s*\|)+\s*$`)
)

func render(t *testing.T, p Page) (page, src string) {
	t.Helper()

	out, err := Render(p)
	if err != nil {
		t.Fatal(err)
	}

	raw, err := fs.ReadFile(bqui.Docs, p.Source())
	if err != nil {
		t.Fatal(err)
	}

	return string(out), string(raw)
}

// TestRenderPages renders every bundled page: tables become tables,
// links between bundled docs point at their pages, no link points at a
// Markdown file, and the output stays proportional to the source.
func TestRenderPages(t *testing.T) {
	for _, p := range Pages {
		out, src := render(t, p)

		if !strings.HasPrefix(out, "<!doctype html>") || !strings.Contains(out, "<title>"+p.Title()+"</title>") {
			t.Errorf("%s: not a titled HTML page", p.File())
		}

		if want, got := len(tableRuleRE.FindAllString(src, -1)), strings.Count(out, "<table>"); got != want {
			t.Errorf("%s: %d tables, want %d (the source's)", p.File(), got, want)
		}

		for _, m := range hrefRE.FindAllStringSubmatch(out, -1) {
			if strings.HasSuffix(strings.SplitN(m[1], "#", 2)[0], ".md") {
				t.Errorf("%s: link to Markdown %q", p.File(), m[1])
			}
		}

		if limit := 4*len(src) + 16<<10; len(out) > limit {
			t.Errorf("%s: %d bytes from %d of Markdown", p.File(), len(out), len(src))
		}

		if got, ok := PageForFile("/" + p.File()); !ok || got != p {
			t.Errorf("PageForFile(%q) = %v, %v", p.File(), got, ok)
		}
	}

	if _, ok := PageForFile("/ROADMAP.html"); ok {
		t.Error("PageForFile found a page that is not bundled")
	}
}

// TestReadmeLinks checks the README's links: the bundled docs it links
// become page links, ROADMAP.md (not bundled) keeps only its text, and
// web links stay.
func TestReadmeLinks(t *testing.T) {
	out, _ := render(t, Overview)

	for _, want := range []string{`href="keybindings.html"`, `href="settings.html"`, `href="https://github.com/ebitengine/purego"`} {
		if !strings.Contains(out, want) {
			t.Errorf("README page has no %s", want)
		}
	}

	if strings.Contains(out, "ROADMAP") && strings.Contains(out, `ROADMAP.md"`) {
		t.Error("README page links to ROADMAP.md")
	}

	if !strings.Contains(out, "docs/ROADMAP.md") {
		t.Error("the ROADMAP link lost its text")
	}

	if !strings.Contains(out, `<a href="index.html" class="current">`) {
		t.Error("the navigation bar does not mark the current page")
	}
}

// TestKeyboardShortcutsPage spot-checks the page Help ▸ Keyboard
// Shortcuts shows.
func TestKeyboardShortcutsPage(t *testing.T) {
	out, _ := render(t, KeyboardShortcuts)

	for _, want := range []string{"<code>bqui.goToDefinition</code>", "<td>F12</td>", "<pre><code"} {
		if !strings.Contains(out, want) {
			t.Errorf("keyboard shortcuts page has no %s", want)
		}
	}
}
