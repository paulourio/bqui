// Package help renders the Markdown docs bundled with bqui (the help
// index, keyboard shortcuts, settings reference) to HTML pages for the
// Help window. Nothing is fetched: the pages, their styles and their
// links between each other all come from the binary.
package help

import (
	"bytes"
	"fmt"
	"html"
	"io/fs"
	"net/url"
	"path"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/paulourio/bqui"
)

// Page is one bundled help page.
type Page int

// The bundled pages, in the order of the pages' navigation bar.
const (
	Overview Page = iota
	KeyboardShortcuts
	SettingsReference
)

// Pages lists every page.
var Pages = []Page{Overview, KeyboardShortcuts, SettingsReference}

type pageInfo struct {
	source, file, title string
}

var pages = map[Page]pageInfo{
	Overview:          {"docs/help.md", "index.html", "bqui Help"},
	KeyboardShortcuts: {"docs/keybindings.md", "keybindings.html", "Keyboard Shortcuts"},
	SettingsReference: {"docs/settings.md", "settings.html", "Settings Reference"},
}

// File is the page's file name under the help URL ("keybindings.html").
func (p Page) File() string { return pages[p].file }

// Title is the page's name in the navigation bar.
func (p Page) Title() string { return pages[p].title }

// Source is the Markdown file the page renders, relative to the module root.
func (p Page) Source() string { return pages[p].source }

// PageForFile returns the page served as file ("" or "/" is the overview).
func PageForFile(file string) (Page, bool) {
	file = strings.TrimPrefix(file, "/")
	if file == "" {
		return Overview, true
	}

	for _, p := range Pages {
		if pages[p].file == file {
			return p, true
		}
	}

	return 0, false
}

// MessageName is the script message channel a page posts an external
// link to when it is clicked, for the app to open in the browser.
const MessageName = "bquiHelp"

// Render returns page p as a complete HTML document.
func Render(p Page) ([]byte, error) {
	info, ok := pages[p]
	if !ok {
		return nil, fmt.Errorf("help: no page %d", p)
	}

	src, err := fs.ReadFile(bqui.Docs, info.source)
	if err != nil {
		return nil, fmt.Errorf("help: %w", err)
	}

	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
			parser.WithASTTransformers(util.Prioritized(linkRewriter{dir: path.Dir(info.source)}, 100)),
		),
	)

	var body bytes.Buffer
	if err := md.Convert(src, &body); err != nil {
		return nil, fmt.Errorf("help: %s: %w", info.source, err)
	}

	var out bytes.Buffer

	out.Grow(body.Len() + len(pageCSS) + len(pageScript) + 1024)
	fmt.Fprintf(&out, `<!doctype html>
<html><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'">
<title>%s</title>
<style>%s</style>
</head><body>
<nav>`, html.EscapeString(info.title), pageCSS)

	for _, q := range Pages {
		cls := ""
		if q == p {
			cls = ` class="current"`
		}

		fmt.Fprintf(&out, `<a href="%s"%s>%s</a>`, pages[q].file, cls, html.EscapeString(pages[q].title))
	}

	out.WriteString("</nav>\n<main>\n")
	out.Write(body.Bytes())
	out.WriteString("</main>\n<script>")
	out.WriteString(pageScript)
	out.WriteString("</script>\n</body></html>\n")

	return out.Bytes(), nil
}

// linkRewriter points links between bundled docs at their pages and
// drops the target of a relative link to a doc that is not bundled
// (ROADMAP.md), keeping its text. Absolute links stay.
type linkRewriter struct {
	dir string // the source's folder, for its relative links
}

func (r linkRewriter) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	var unbundled []*ast.Link

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		link, ok := n.(*ast.Link)
		if !entering || !ok {
			return ast.WalkContinue, nil
		}

		if dest, ok := r.rewrite(string(link.Destination)); ok {
			link.Destination = []byte(dest)
		} else {
			unbundled = append(unbundled, link)
		}

		return ast.WalkContinue, nil
	})

	// Replace each unbundled link by its children, after the walk.
	for _, link := range unbundled {
		parent := link.Parent()

		for c := link.FirstChild(); c != nil; {
			next := c.NextSibling()
			parent.InsertBefore(parent, link, c)
			c = next
		}

		parent.RemoveChild(parent, link)
	}
}

// rewrite returns the destination a link keeps or gets, and false for a
// relative link to a file that is not bundled.
func (r linkRewriter) rewrite(dest string) (string, bool) {
	u, err := url.Parse(dest)
	if err != nil {
		return "", false
	}

	if u.Scheme != "" || u.Host != "" || u.Path == "" { // web links and #anchors
		return dest, true
	}

	target := path.Clean(path.Join(r.dir, u.Path))

	for _, p := range Pages {
		if pages[p].source == target {
			if u.Fragment != "" {
				return pages[p].file + "#" + u.Fragment, true
			}

			return pages[p].file, true
		}
	}

	return "", false
}

// pageScript sends a click on a web link to the app (MessageName), which
// opens it in the browser; the help window itself never leaves the
// bundled pages.
const pageScript = `document.addEventListener('click', function (e) {
  var a = e.target.closest && e.target.closest('a[href]');
  if (!a || !/^https?:/i.test(a.href)) return;
  e.preventDefault();
  var h = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.` + MessageName + `;
  if (h) h.postMessage(a.href);
});`

const pageCSS = `
:root { color-scheme: light dark; --fg: #1d1d1f; --muted: #6e6e73; --bg: #ffffff;
  --rule: #d2d2d7; --code: #f2f2f5; --link: #0066cc; --nav: #f5f5f7; }
@media (prefers-color-scheme: dark) {
  :root { --fg: #f5f5f7; --muted: #a1a1a6; --bg: #1e1e1e; --rule: #3a3a3c;
    --code: #2c2c2e; --link: #4da3ff; --nav: #252526; }
}
html { background: var(--bg); }
body { margin: 0; font: 13px/1.5 -apple-system, system-ui, sans-serif; color: var(--fg); background: var(--bg); }
nav { position: sticky; top: 0; display: flex; gap: 4px; padding: 8px 16px;
  background: var(--nav); border-bottom: 1px solid var(--rule); }
nav a { padding: 3px 10px; border-radius: 6px; color: var(--fg); text-decoration: none; }
nav a.current { background: var(--rule); font-weight: 600; }
main { max-width: 860px; padding: 8px 24px 40px; }
h1 { font-size: 22px; } h2 { font-size: 17px; margin-top: 28px; } h3 { font-size: 14px; }
a { color: var(--link); }
code, pre { font: 12px/1.45 ui-monospace, SFMono-Regular, Menlo, monospace; }
code { background: var(--code); padding: 1px 4px; border-radius: 4px; }
pre { background: var(--code); padding: 10px 12px; border-radius: 6px; overflow-x: auto; }
pre code { background: none; padding: 0; }
table { border-collapse: collapse; margin: 12px 0; }
th, td { border: 1px solid var(--rule); padding: 4px 8px; text-align: left; vertical-align: top; }
th { background: var(--nav); }
`
