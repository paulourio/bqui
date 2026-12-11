package app

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/search"
)

// noLabels is a label lookup for trees whose nodes have none.
func noLabels(uint64) map[string]string { return nil }

// labeledExplorer is an explorer over seedBackend with labels: dataset d1
// has env=prod, d2 none; table t1 (in every dataset) has tier=gold. p1, d1
// and d2 are expanded. The fake search answers a label-only search with a
// dataset hit d9 labeled env=prod.
func labeledExplorer(t *testing.T) (*Explorer, *uiLoop, *fakeSearch, chan SearchStatus) {
	t.Helper()

	be := seedBackend()
	be.datasets[0].Labels = map[string]string{"env": "prod"}
	be.tables[0].Labels = map[string]string{"tier": "gold"}

	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{"": {{
		Kind: catalog.SearchKindDataset, Project: "p1", Dataset: "d9", Labels: map[string]string{"env": "prod"},
	}}}}
	e, l := newTestExplorer(t, be)
	done := make(chan SearchStatus, 16)

	l.do(func() {
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"p1"})
	})

	expandAndWait(t, e, l, find(t, e, l, "p1", "", ""))
	expandAndWait(t, e, l, find(t, e, l, "p1", "d1", ""))
	expandAndWait(t, e, l, find(t, e, l, "p1", "d2", ""))

	return e, l, fs, done
}

func TestExplorerFiltersByLabel(t *testing.T) {
	e, l, fs, done := labeledExplorer(t)
	p1 := find(t, e, l, "p1", "", "")
	d1 := find(t, e, l, "p1", "d1", "")
	d2 := find(t, e, l, "p1", "d2", "")

	l.do(func() { e.SetFilter("l:env=prod") })
	waitSearch(t, done)

	// The labeled dataset shows with its whole subtree and its project; the
	// catalog's labeled hit d9 joins it; the unlabeled d2 is hidden.
	if got := titles(e, l, RootID); !slices.Equal(got, []string{"p1"}) {
		t.Errorf("roots = %v", got)
	}

	if got := titles(e, l, p1); !slices.Equal(got, []string{"d1", "d9"}) {
		t.Errorf("l:env=prod datasets = %v", got)
	}

	if got := titles(e, l, d1); len(got) != 4 {
		t.Errorf("l:env=prod hid part of d1's subtree: %v", got)
	}

	fs.mu.Lock()
	preds := slices.Clone(fs.preds)
	fs.mu.Unlock()

	if len(preds) != 1 || !reflect.DeepEqual(preds[0].Labels, []catalog.LabelFilter{{Key: "env", Value: "prod"}}) {
		t.Errorf("catalog searches %+v, want one with the label", preds)
	}

	// A table label keeps that table in each dataset, and drops routines
	// and models, which have no labels.
	l.do(func() { e.SetFilter("l:tier") })
	waitSearch(t, done)

	for _, ds := range []uint64{d1, d2} {
		if got := titles(e, l, ds); !slices.Equal(got, []string{"t1"}) {
			t.Errorf("l:tier under %d = %v", ds, got)
		}
	}

	// A negated label hides the labeled dataset's own row match; d2 stays.
	l.do(func() { e.SetFilter("-l:env=prod") })
	waitSearch(t, done)

	if got := titles(e, l, p1); !slices.Contains(got, "d2") {
		t.Errorf("-l:env=prod datasets = %v", got)
	}
}

// TestExplorerWindowHidesCatalog checks the phase-1 rule: catalog objects
// have no times yet, so a window shows no node and starts no search.
func TestExplorerWindowHidesCatalog(t *testing.T) {
	e, l, fs, _ := labeledExplorer(t)

	l.do(func() { e.SetFilter("past:1d") })
	time.Sleep(2 * searchDelay)

	if got := titles(e, l, RootID); len(got) != 0 {
		t.Errorf("past:1d shows %v", got)
	}

	fs.mu.Lock()
	n := len(fs.preds)
	fs.mu.Unlock()

	if n != 0 {
		t.Errorf("a window started %d catalog searches", n)
	}

	// The window's control: the same filter without it searches.
	l.do(func() { e.SetFilter("l:env") })
	time.Sleep(2 * searchDelay)

	fs.mu.Lock()
	n = len(fs.preds)
	fs.mu.Unlock()

	if n != 1 {
		t.Errorf("l:env started %d catalog searches, want 1", n)
	}
}

func TestCatalogPredicateLabelsAndOtherKinds(t *testing.T) {
	parse := func(s string) search.Query { return ExplorerBox.Filter(search.Parse(s, explorerGrammar)) }

	got := catalogPredicate(parse("orders l:env=prod -l:tier"))
	want := catalog.SearchPredicate{
		Any:    catalog.TextFilter{Must: []string{"orders"}},
		Labels: []catalog.LabelFilter{{Key: "env", Value: "prod"}, {Key: "tier", Negated: true}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("labels predicate = %+v, want %+v", got, want)
	}

	if got, want := catalogPredicate(parse("orders j:x state:done")), catalogPredicate(parse("orders")); !reflect.DeepEqual(got, want) {
		t.Errorf("job qualifiers changed the predicate: %+v, want %+v", got, want)
	}
}

func TestTableEntryLabelsReachInfo(t *testing.T) {
	entries := buildDatasetEntries(ObjectInfo{Project: "p", Dataset: "d"}, datasetListing{tables: []bq.TableEntry{
		{Ref: bq.TableRef{Project: "p", Dataset: "d", Table: "t"}, Type: "TABLE", Labels: map[string]string{"a": "b"}},
	}})

	if len(entries) != 1 || entries[0].info.Labels["a"] != "b" {
		t.Errorf("entries = %+v", entries)
	}
}
