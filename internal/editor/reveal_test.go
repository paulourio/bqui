package editor

import (
	"strings"
	"testing"
)

// TestRevealNearTopScript verifies bqui-editor.js handles the nearTop flag on
// reveal messages alongside the default center-if-outside-viewport behavior.
func TestRevealNearTopScript(t *testing.T) {
	js, err := web.ReadFile("web/bqui-editor.js")
	if err != nil {
		t.Fatal(err)
	}

	src := string(js)
	for _, want := range []string{
		"case 'reveal':",
		"p.nearTop",
		"ed.revealPositionNearTop(to)",
		"ed.revealPositionInCenterIfOutsideViewport(to)",
		"p.focus !== false",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("bqui-editor.js lacks %q", want)
		}
	}
}
