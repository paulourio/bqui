//go:build darwin

package ui

import (
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/sqlorder"
)

// The query's own order on the column titles: a result whose query ends
// with an ORDER BY (sqlorder.Analyze) shows ▲/▼ on the columns it orders
// by, the first key primary, until the user sorts; the server's order
// shows them again. A query bqui cannot be sure of shows none, and so do
// previews.

// queryKey is a key of the query's own order, on a leaf column.
type queryKey struct {
	col  int
	desc bool
}

// startQueryOrder reads the shown run's own order off the main thread,
// once its columns arrived.
func (p *ResultsPane) startQueryOrder() {
	run, sql, cols := p.run, runSQL(p.snap), p.cols
	if run == nil || sql == "" || p.snap.Kind == app.RunKindPreview {
		return
	}

	go func() {
		keys := queryOrder(sqlorder.Analyze(sql), cols)

		p.post(func() {
			if run == p.run {
				p.sort.query = keys
				p.syncSortIndicators()
			}
		})
	}()
}

// queryOrder maps an order's keys to leaf columns: by name (a struct path
// by its dotted name), case-insensitively and only when one column has
// it, or by position among the top-level columns. The keys stop at the
// first that maps to none.
func queryOrder(o sqlorder.Order, cols []results.Column) []queryKey {
	if !o.Sure {
		return nil
	}

	var out []queryKey

	for _, k := range o.Keys {
		i := -1

		switch {
		case k.Ordinal > 0:
			i = topLevelColumn(cols, k.Ordinal-1)
		case k.Path != nil:
			i = namedColumn(cols, strings.Join(k.Path, "."))
		}

		if i < 0 {
			break
		}

		out = append(out, queryKey{col: i, desc: k.Desc})
	}

	return out
}

// namedColumn is the one leaf column named name (case-insensitive), or -1.
func namedColumn(cols []results.Column, name string) int {
	found := -1

	for i, c := range cols {
		if strings.EqualFold(c.Name, name) && !c.Repeated {
			if found >= 0 {
				return -1
			}

			found = i
		}
	}

	return found
}

// topLevelColumn is the leaf column that is top-level field i (not a
// struct), or -1.
func topLevelColumn(cols []results.Column, i int) int {
	for j, c := range cols {
		if len(c.Path) == 1 && c.Path[0] == i && !c.Repeated {
			return j
		}
	}

	return -1
}

// queryIndicators are the query's own arrows and its primary column.
func (p *ResultsPane) queryIndicators() (map[string]appkit.SortDir, string) {
	if len(p.sort.query) == 0 {
		return nil, ""
	}

	m := make(map[string]appkit.SortDir, len(p.sort.query))
	for _, k := range p.sort.query {
		m[columnID(k.col)] = sortDir(k.desc)
	}

	return m, columnID(p.sort.query[0].col)
}

func columnID(i int) string { return colPrefix + strconv.Itoa(i) }

func sortDir(desc bool) appkit.SortDir {
	if desc {
		return appkit.SortDescending
	}

	return appkit.SortAscending
}
