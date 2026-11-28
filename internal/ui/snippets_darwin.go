package ui

import (
	"log/slog"
	"os"
	"slices"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// snippetLoads tracks snippet reloads, so a slow load that finishes after a
// newer one never replaces its result. Main thread only.
type snippetLoads struct {
	gen     uint64
	folders []string // of the last load, to skip reloading the same set
}

// reloadSnippets reads the snippets for the open query (its folders'
// .bqlang/snippets and the user's folder) on a worker goroutine and hands
// them to the editor. force reloads even when the folders are unchanged,
// because the files may have been edited (on activation).
func (s *Shell) reloadSnippets(force bool) {
	home, _ := os.UserHomeDir()

	userConfig := ""
	if s.opts.Config != nil {
		userConfig = s.opts.Config.UserConfigPath()
	}

	folders := app.SnippetFolders(s.Workspace.DocPath(), home, userConfig)
	if !force && slices.Equal(folders, s.snippets.folders) {
		return
	}

	s.snippets.gen++
	s.snippets.folders = folders
	gen := s.snippets.gen

	go func() {
		list, warnings := app.LoadSnippets(folders)

		objc.Main(func() {
			if gen != s.snippets.gen {
				return
			}

			s.Editor.SetSnippets(list)

			for _, w := range warnings {
				slog.Default().Warn("snippets", "warning", w)
			}

			if len(warnings) > 0 {
				s.status(warnings[0])
			}
		})
	}()
}

// Snippets reports how many snippet loads ran and the folders of the last
// one (smoke checks).
func (s *Shell) Snippets() (loads uint64, folders []string) {
	return s.snippets.gen, slices.Clone(s.snippets.folders)
}
