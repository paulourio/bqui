package app

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/search"
)

// The explorer filter shows the matching nodes plus their ancestors, so the
// dataset "sales" appears whenever one of its tables does.
func TestTreeTextVisibleFollowsGrammar(t *testing.T) {
	tr := NewTree()
	sales := tr.Add(RootID, KindDataset, "sales", "")
	table := tr.Add(sales, KindTable, "daily_orders", "")
	view := tr.Add(sales, KindView, "daily_orders_v", "")
	staging := tr.Add(sales, KindTable, "staging_orders", "")
	names := map[uint64]string{
		sales: "sales", table: "daily_orders", view: "daily_orders_v", staging: "staging_orders",
	}

	shown := func(q string) []string {
		vis := tr.textVisible(search.Parse(q, explorerGrammar), noLabels)

		var out []string
		for id, name := range names {
			if vis[id] {
				out = append(out, name)
			}
		}

		slices.Sort(out)

		return out
	}

	tests := []struct {
		query string
		want  []string
	}{
		// A bare term matches names, so the dataset itself shows too.
		{"daily", []string{"daily_orders", "daily_orders_v", "sales"}},
		{"sales", []string{"daily_orders", "daily_orders_v", "sales", "staging_orders"}},
		// tb: matches table-like nodes only; the dataset shows as an ancestor.
		{"tb:order", []string{"daily_orders", "daily_orders_v", "sales", "staging_orders"}},
		{"tb:_v", []string{"daily_orders_v", "sales"}},
		{"tb:view", nil}, // tb: is the name, not the kind
		{"tb:sales", nil},
		{"tb:daily -staging", []string{"daily_orders", "daily_orders_v", "sales"}},
		// ds: is the dataset name; tables inside it match.
		{"ds:sales tb:staging", []string{"sales", "staging_orders"}},
		{"ds:sales daily", []string{"daily_orders", "daily_orders_v", "sales"}},
		{"ds:sales", []string{"daily_orders", "daily_orders_v", "sales", "staging_orders"}},
		{"ds:other tb:daily", nil},
		{`"daily_orders"`, []string{"daily_orders", "daily_orders_v", "sales"}},
		{`"daily orders"`, nil},
		{"kind:table", nil},
	}

	for _, tc := range tests {
		if got := shown(tc.query); !slices.Equal(got, tc.want) {
			t.Errorf("filter %q shows %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestFilterJobRowsFollowsGrammar(t *testing.T) {
	rows := []JobRow{
		{Ref: bq.JobRef{JobID: "j1"}, State: "done", User: "ann", SQL: "SELECT word FROM shakespeare"},
		{Ref: bq.JobRef{JobID: "j2"}, State: "error", User: "bob", SQL: "SELEC 1"},
		{Ref: bq.JobRef{JobID: "j3"}, State: "done", User: "bob", SQL: "SELECT 2"},
	}

	tests := []struct {
		query string
		want  []string
	}{
		{"", []string{"j1", "j2", "j3"}},
		{"state:", []string{"j1", "j2", "j3"}},
		{"state:error", []string{"j2"}},
		{"-state:error", []string{"j1", "j3"}},
		{"user:bob -state:error", []string{"j3"}},
		{"job:j2", []string{"j2"}},
		// job:j bob -error: the job ID contains "j", and "bob" and "error"
		// are searched anywhere else in the job's info.
		{"job:j bob -error", []string{"j3"}},
		{"job:j1 word", []string{"j1"}},
		{"job:j -bob", []string{"j1"}},
		{"select", []string{"j1", "j3"}},
		{`"from shakespeare"`, []string{"j1"}},
		{"bob", []string{"j2", "j3"}},
		{"-error", []string{"j1", "j3"}},
		{"kind:table", nil},
	}

	for _, tc := range tests {
		var got []string
		for _, r := range FilterJobRows(rows, tc.query) {
			got = append(got, r.Ref.JobID)
		}

		if !slices.Equal(got, tc.want) {
			t.Errorf("FilterJobRows(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
}
