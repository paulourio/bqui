package settings

import (
	"strings"
)

// ModifiedToken in a search keeps only the rows the tab's file sets.
const ModifiedToken = "@modified"

// Filter returns the rows that match a search: every word must appear in
// the row's path, title, description or section title, ignoring case, and
// ModifiedToken keeps only the rows set in the tab's file.
func Filter(rows []Row, query string) []Row {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return rows
	}

	var out []Row

	for _, r := range rows {
		if matches(r, words) {
			out = append(out, r)
		}
	}

	return out
}

func matches(r Row, words []string) bool {
	text := strings.ToLower(r.Path + "\n" + r.Title + "\n" + r.Description + "\n" + SectionTitle(r.Section()))

	for _, w := range words {
		if w == ModifiedToken {
			if !r.Set {
				return false
			}

			continue
		}

		if !strings.Contains(text, w) {
			return false
		}
	}

	return true
}

// sections lists the window's sidebar in order; the [ui] ones show only
// on the User tab.
var sections = []struct{ key, title string }{
	{"ui.appearance", "Appearance"},
	{"ui.folders", "Folders"},
	{"ui.editor", "Editor"},
	{"ui.vim", "Vim"},
	{"ui.completion", "Completion"},
	{"ui.compose", "Compose"},
	{"ui.results", "Results"},
	{"ui.preview", "Table Preview"},
	{"ui.lineage", "Lineage"},
	{"ui.catalog", "Catalog"},
	{"ui.snapshots", "Snapshots"},
	{"ui.usage", "Usage"},
	{"format", "Format"},
	{"lint", "Lint"},
	{"cost", "Cost"},
	{"ui.labels", "Labels"}, // shown with the label tables below
	{"labels", "Labels"},
	{"billing_labels", "Labels"},
	{"", "File"},
}

// SectionTitle names a section (Setting.Section) for the sidebar.
func SectionTitle(section string) string {
	for _, s := range sections {
		if s.key == section {
			return s.title
		}
	}

	return section
}

// Sections returns the sidebar titles of a level, in order, without
// repeats.
func Sections(level Level) []string {
	var out []string

	for _, s := range sections {
		if strings.HasPrefix(s.key, "ui.") && level != LevelUser {
			continue
		}

		if len(out) == 0 || out[len(out)-1] != s.title {
			out = append(out, s.title)
		}
	}

	return out
}
