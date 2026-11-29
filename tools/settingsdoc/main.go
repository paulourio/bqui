// Command settingsdoc rewrites the generated [ui] tables of docs/settings.md
// from the settings schema. Run it from the repository root:
//
//	go run ./tools/settingsdoc
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/paulourio/bqui/internal/settings"
)

func main() {
	path := filepath.Join("docs", "settings.md")

	doc, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	out, err := settings.RenderDoc(string(doc))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if err := os.WriteFile(path, []byte(out), 0o644); err != nil { //nolint:gosec // a doc, world-readable
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
