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

// TestPageLinks checks the links of the pages: the bundled docs the index
// links become page links, compose.md (not bundled) keeps only its text,
// and the navigation bar marks the current page.
func TestPageLinks(t *testing.T) {
	out, _ := render(t, Overview)

	for _, want := range []string{`href="keybindings.html"`, `href="vim.html"`, `href="settings.html"`, `<a href="index.html" class="current">`, "~/Documents/bqui/libraries"} {
		if !strings.Contains(out, want) {
			t.Errorf("index page has no %s", want)
		}
	}

	settings, _ := render(t, SettingsReference)

	if strings.Contains(settings, `compose.md"`) || !strings.Contains(settings, "described in compose.md.") {
		t.Error("the compose.md link kept its target or lost its text")
	}
}

// TestLinkRewrite checks each kind of link destination.
func TestLinkRewrite(t *testing.T) {
	r := linkRewriter{dir: "docs"}

	for dest, want := range map[string]string{
		"keybindings.md":           "keybindings.html",
		"settings.md#limits":       "settings.html#limits",
		"../docs/help.md":          "index.html",
		"#conditions":              "#conditions",
		"https://example.com/x.md": "https://example.com/x.md",
		"ROADMAP.md":               "",
		"../README.md":             "",
	} {
		got, ok := r.rewrite(dest)
		if got != want || ok != (want != "") {
			t.Errorf("rewrite(%q) = %q, %v; want %q", dest, got, ok, want)
		}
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

// TestVimModePageSync checks that Help ▸ Vim Mode renders cleanly and covers
// the canonical chords registered in internal/vimnav.
func TestVimModePageSync(t *testing.T) {
	out, src := render(t, VimMode)

	for _, want := range []string{
		`<a href="vim.html" class="current">Vim Mode</a>`,
		`href="keybindings.html"`,
		`href="settings.html"`,
		"[ui.vim]",
		"<leader>sk",
		"<leader>?",
		"which-key",
		"V-LINE",
		"V-BLOCK",
		"⌃V",
		"Query Partition",
		"gra",
		"grn",
		"grr",
		"gO",
		"gcc",
	} {
		if !strings.Contains(out, want) && !strings.Contains(src, want) {
			t.Errorf("Vim Mode help page missing %q", want)
		}
	}
}
