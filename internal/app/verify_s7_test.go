package app

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/sidebar"
	"github.com/paulourio/bqui/internal/store"
)

func collectQueryNotes(items []sidebar.Item[ItemKind]) []sidebar.Item[ItemKind] {
	var out []sidebar.Item[ItemKind]
	var walk func([]sidebar.Item[ItemKind])
	walk = func(list []sidebar.Item[ItemKind]) {
		for _, it := range list {
			if it.Kind.Source == SourceQueries && it.Kind.Query == QueryNote {
				out = append(out, it)
			}
			walk(it.Children)
		}
	}
	walk(items)
	return out
}

func TestAuditS7_8_QueryItemsSilentlyDropsAllFsboundTruncations(t *testing.T) {
	tree := store.Tree{
		Root:          "/tmp/lib",
		RootTruncated: true,
		FolderLimit:   500,
		SkippedDirs:   17,
		EntryBudget:   10000,
		HitDepthLimit: true,
		MaxDepth:      12,
		Dirs: []store.DirNode{
			{
				Name:      "analytics",
				RelDir:    "analytics",
				Path:      "/tmp/lib/analytics",
				Truncated: true,
				Limit:     500,
				Queries: []store.Query{
					{Name: "q1.sql", Path: "/tmp/lib/analytics/q1.sql"},
				},
			},
		},
	}

	items := QueryItems(tree, nil)
	notes := collectQueryNotes(items)
	if len(notes) != 4 {
		t.Fatalf("got %d QueryNote items, want 4 (RootTruncated, SkippedDirs, HitDepthLimit, DirNode.Truncated): %+v", len(notes), notes)
	}

	for _, n := range notes {
		if !n.Unmatched {
			t.Errorf("QueryNote %q has Unmatched=false, want true", n.Key)
		}
		if !strings.HasPrefix(n.Key, "note:") {
			t.Errorf("QueryNote key = %q, want prefix \"note:\"", n.Key)
		}
		if n.Title == "" || n.Detail == "" {
			t.Errorf("QueryNote %q has empty Title/Detail: title=%q detail=%q", n.Key, n.Title, n.Detail)
		}
	}

	// Verify all four truncation notices are present in expected locations (3 top-level, 1 inside analytics).
	var topTitles, folderTitles []string
	for _, it := range items {
		if it.Kind.Source == SourceQueries && it.Kind.Query == QueryNote {
			topTitles = append(topTitles, it.Title)
		}
		if it.Key == "dir:analytics" {
			for _, ch := range it.Children {
				if ch.Kind.Source == SourceQueries && ch.Kind.Query == QueryNote {
					folderTitles = append(folderTitles, ch.Title)
				}
			}
		}
	}

	topJoined := strings.Join(topTitles, " | ")
	for _, want := range []string{"500 folders", "17 more folders are not listed", "deeper than 12 levels"} {
		if !strings.Contains(topJoined, want) {
			t.Errorf("top-level QueryNote titles %q missing %q", topJoined, want)
		}
	}
	if len(folderTitles) != 1 || !strings.Contains(folderTitles[0], "500 files") {
		t.Errorf("folder QueryNote titles = %v, want one mentioning \"500 files\"", folderTitles)
	}
}
