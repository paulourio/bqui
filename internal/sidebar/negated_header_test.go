package sidebar

import (
	"slices"
	"testing"
	"time"
)

// TestNegatedTermKeepsSectionHeaders: a negated term never hides an
// unmatched item (a section header, a group, a placeholder), so it cannot
// take a whole section with it.
func TestNegatedTermKeepsSectionHeaders(t *testing.T) {
	orders := []string{
		"folders", "q:reports", "q:reports/daily.sql",
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders", "cat/proj/staging", "cat/proj/staging/orders",
	}

	cases := []struct {
		input string
		want  []string
	}{
		{"orders", orders},
		{"orders -folders", orders},
		{"orders -tables", orders},
		{"orders -query", orders},
		{"orders -explorer", orders},
		{"-current", []string{
			"folders", "q:reports", "q:reports/daily.sql", "q:adhoc.sql",
			"current", "dst", "dst/proj", "dst/proj/sales", "dst/proj/sales/out_totals",
			"ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
			"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders", "cat/proj/sales/loading",
			"cat/proj/staging", "cat/proj/staging/orders",
		}},
		// Control: a negated term still hides a matched item and its subtree.
		{"orders -staging", []string{
			"folders", "q:reports", "q:reports/daily.sql",
			"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
			"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
		}},
	}

	for _, c := range cases {
		if got := keys(Build(fixture(), Parse(c.input, time.Time{}))); !slices.Equal(got, c.want) {
			t.Errorf("Build(%q) = %v\nwant %v", c.input, got, c.want)
		}
	}
}
