package app

import (
	"reflect"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/search"
)

// The explorer's filter states its catalog search as a predicate: qualifiers
// reach the catalog's fields, and negated terms are excluded there.
func TestCatalogPredicateStatesFilter(t *testing.T) {
	cases := []struct {
		filter string
		want   catalog.SearchPredicate
	}{
		{"orders", catalog.SearchPredicate{Any: catalog.TextFilter{Must: []string{"orders"}}}},
		{`"daily orders"`, catalog.SearchPredicate{Any: catalog.TextFilter{Must: []string{"daily orders"}}}},
		{"tb:orders -ds:staging", catalog.SearchPredicate{
			Leaf:    catalog.TextFilter{Must: []string{"orders"}},
			Dataset: catalog.TextFilter{MustNot: []string{"staging"}},
		}},
		{"pj:proj -sales -daily", catalog.SearchPredicate{
			Project: catalog.TextFilter{Must: []string{"proj"}},
			Any:     catalog.TextFilter{MustNot: []string{"sales", "daily"}},
		}},
	}

	for _, tc := range cases {
		got := catalogPredicate(search.Parse(tc.filter, explorerGrammar))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("filter %q\n got  %+v\n want %+v", tc.filter, got, tc.want)
		}
	}
}

// A filter that names a qualifier with no value has no term, so it sends no
// catalog search.
func TestCatalogPredicateEmptyForNoTerm(t *testing.T) {
	if p := catalogPredicate(search.Parse("tb:", explorerGrammar)); !p.Empty() {
		t.Fatalf("tb: with no value gave predicate %+v", p)
	}
}

// A qualified filter reaches the catalog as a predicate, and a filter with no
// term sends no search.
func TestExplorerSendsFilterAsPredicate(t *testing.T) {
	fs := &fakeSearch{}
	e, l, done := searchExplorer(t, fs)

	l.do(func() { e.SetFilter("tb:ordr -ds:staging") })
	waitSearch(t, done)

	want := catalog.SearchPredicate{
		Leaf:    catalog.TextFilter{Must: []string{"ordr"}},
		Dataset: catalog.TextFilter{MustNot: []string{"staging"}},
	}

	fs.mu.Lock()
	preds := fs.preds
	fs.mu.Unlock()

	if len(preds) != 1 || !reflect.DeepEqual(preds[0], want) {
		t.Fatalf("searches %+v, want one with %+v", preds, want)
	}

	l.do(func() { e.SetFilter("tb:") })
	time.Sleep(2 * searchDelay)

	fs.mu.Lock()
	n := len(fs.preds)
	fs.mu.Unlock()

	if n != 1 {
		t.Fatalf("a filter with no term started a search: %d searches", n)
	}
}
