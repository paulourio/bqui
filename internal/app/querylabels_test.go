package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/sidebar"
	"github.com/paulourio/bqui/internal/store"
)

// TestSavedQueryLabelsReachTheSidebar reads header labels from query files
// and checks that the sidebar's l: and w: find them through QueryItems.
func TestSavedQueryLabelsReachTheSidebar(t *testing.T) {
	dir := t.TempDir()
	labeled := filepath.Join(dir, "finance", "rev.sql")
	plain := filepath.Join(dir, "plain.sql")

	if err := os.MkdirAll(filepath.Dir(labeled), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(labeled, []byte("/* bqui\n[labels]\nteam = \"data\"\n*/\nSELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(plain, []byte("SELECT 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tree := store.Tree{
		Dirs: []store.DirNode{{RelDir: "finance", Name: "finance", Queries: []store.Query{
			{Name: "rev", Path: labeled, Workbook: "finance", Modified: time.Now()},
		}}},
		Queries: []store.Query{{Name: "plain", Path: plain}},
	}

	labels, cut := QueryLabels(context.Background(), tree)
	if cut || len(labels) != 1 || labels[labeled]["team"] != "data" {
		t.Fatalf("labels = %v (cut %v)", labels, cut)
	}

	items := QueryItems(tree, func(p string) map[string]string { return labels[p] })

	for in, want := range map[string][]string{
		"l:team=data":  {"dir:finance", "query:" + labeled},
		"-l:team":      {"dir:finance", "query:" + plain}, // the folder itself has no labels
		"w:finance":    {"dir:finance", "query:" + labeled},
		"past:1d plai": nil, // the plain query has no time
	} {
		var got []string
		for _, r := range sidebar.Build(items, sidebar.Parse(in, time.Now())) {
			got = append(got, r.Key)
		}

		if len(got) != len(want) || (len(want) > 0 && (got[0] != want[0] || got[len(got)-1] != want[len(want)-1])) {
			t.Errorf("%q rows = %v, want %v", in, got, want)
		}
	}

	// The byte budget: a tree read past it stops and says so.
	if _, cut := queryLabels(context.Background(), tree, 1); !cut {
		t.Error("a 1-byte budget read every header")
	}
}
