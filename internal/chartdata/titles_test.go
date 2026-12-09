package chartdata

import (
	"reflect"
	"testing"
)

func TestTitles(t *testing.T) {
	g := memGrid(fields("day:STRING", "country:STRING", "revenue:FLOAT64", "orders:INT64"), [][]any{
		{"mon", "BR", 1.0, int64(2)}, {"mon", "US", 3.0, int64(4)}, {"tue", "BR", 5.0, int64(6)},
	})
	names := map[string]string{"day": "Day", "country": "Country", "revenue": "Revenue (USD)"}
	title := func(c string) string {
		if n, ok := names[c]; ok {
			return n
		}

		return c
	}

	for _, tc := range []struct {
		name  string
		picks Picks
		want  Titles
	}{
		{
			"one Y",
			Picks{Kind: Bar, X: "day", Y: []string{"revenue"}},
			Titles{X: "Day", Y: "Revenue (USD)", Series: []string{"Revenue (USD)"}},
		},
		{
			"two Y, one not renamed",
			Picks{Kind: Line, X: "day", Y: []string{"revenue", "orders"}},
			Titles{X: "Day", Y: "Revenue (USD), orders", Series: []string{"orders", "Revenue (USD)"}},
		}, // largest total first
		{
			"breakdown of one Y",
			Picks{Kind: Stacked, X: "day", Y: []string{"revenue"}, Breakdown: "country"},
			Titles{X: "Day", Y: "Revenue (USD)", Legend: "Country", Series: []string{"BR", "US"}},
		},
		{
			"breakdown of two Y",
			Picks{Kind: Bar, X: "day", Y: []string{"orders", "revenue"}, Breakdown: "country"},
			Titles{X: "Day", Y: "orders, Revenue (USD)", Legend: "Country", Series: []string{"orders · BR", "Revenue (USD) · BR", "orders · US", "Revenue (USD) · US"}},
		},
		{
			"heatmap rows by breakdown",
			Picks{Kind: Heatmap, X: "day", Y: []string{"revenue"}, Breakdown: "country"},
			Titles{X: "Day", Y: "Country", Legend: "Revenue (USD)", Series: []string{"BR", "US"}},
		},
		{
			"heatmap rows by Y",
			Picks{Kind: Heatmap, X: "day", Y: []string{"revenue", "orders"}},
			Titles{X: "Day", Series: []string{"orders", "Revenue (USD)"}},
		},
		{
			"heatmap single Y without breakdown",
			Picks{Kind: Heatmap, X: "day", Y: []string{"revenue"}},
			Titles{X: "Day", Legend: "Revenue (USD)", Series: []string{"Revenue (USD)"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := build(t, g, tc.picks)

			got := c.Titles(title)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}

			// Without titles, the series are named as Build names them.
			plain := c.Titles(nil)
			for i, s := range c.Series {
				if plain.Series[i] != s.Name {
					t.Errorf("series %d: %q, Build named it %q", i, plain.Series[i], s.Name)
				}
			}
		})
	}
}
