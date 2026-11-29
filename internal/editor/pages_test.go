package editor

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// assetRef finds the files a page loads: url(...) in its styles and the
// src and href attributes of its tags.
var assetRef = regexp.MustCompile(`url\("([^"]+)"\)|(?:src|href)="([^"]+)"`)

// Every file an embedded page names must be served: a page that names a
// file the assets no longer hold (a renamed font, say) loads without it.
func TestPagesReferenceServedAssets(t *testing.T) {
	pages, err := fs.Glob(web, "web/*.html")
	if err != nil || len(pages) < 2 {
		t.Fatalf("pages %v, %v", pages, err)
	}

	for _, page := range pages {
		body, err := web.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}

		refs := 0

		for _, m := range assetRef.FindAllStringSubmatch(string(body), -1) {
			ref := m[1] + m[2]
			if strings.Contains(ref, ":") || strings.HasPrefix(ref, "#") {
				continue // another scheme, or a fragment
			}

			refs++

			if _, err := Open("/" + strings.TrimPrefix(ref, "/")); err != nil {
				t.Errorf("%s names %q, which is not served: %v", page, ref, err)
			}
		}

		if refs == 0 {
			t.Errorf("%s: no asset references found (the pattern no longer matches)", page)
		}
	}
}
