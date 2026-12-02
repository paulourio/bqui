package results

// SortKey is the order a grid is shown in: by leaf column Col, ascending
// or descending, when On; the server's order otherwise. The zero value
// is the server's order.
type SortKey struct {
	Col  int
	Desc bool
	On   bool
}

// ServerOrder is the order the rows arrived in.
var ServerOrder = SortKey{}

// SortBy is the order by leaf column col.
func SortBy(col int, desc bool) SortKey { return SortKey{Col: col, Desc: desc, On: true} }

// NextSort is the order after a click on column col's title: a new
// column sorts ascending, then descending, then returns to the server's
// order.
//
// own is the primary key of the query's own ORDER BY (ServerOrder when it
// has none). The server's order already shows own's column sorted, so on
// that column a click only turns the shown direction around, and own's
// direction is the server's order rather than a sort that would repeat it.
func NextSort(cur, own SortKey, col int) SortKey {
	if own.On && own.Col == col {
		desc := false // from another column: ascending, as a new column

		switch {
		case !cur.On:
			desc = !own.Desc
		case cur.Col == col:
			desc = !cur.Desc
		}

		if desc == own.Desc {
			return ServerOrder
		}

		return SortBy(col, desc)
	}

	switch {
	case !cur.On || cur.Col != col:
		return SortBy(col, false)
	case !cur.Desc:
		return SortBy(col, true)
	default:
		return ServerOrder
	}
}
