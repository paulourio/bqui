package app

import "github.com/paulourio/bqui/internal/settings"

// FolderExtensions reads [ui.folders] extensions from the user file's [ui]
// table: the file extensions a library lists as queries, the first being a
// new query's. A missing or invalid value gives store.DefaultQueryExts, with
// a warning for an invalid one.
func FolderExtensions(ui map[string]any) (exts, warnings []string) {
	values, warnings := settings.ReadUI(ui, "folders")
	exts, _ = values["extensions"].([]string)

	return exts, warnings
}
