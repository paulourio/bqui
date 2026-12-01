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
func NextSort(cur SortKey, col int) SortKey {
	switch {
	case !cur.On || cur.Col != col:
		return SortBy(col, false)
	case !cur.Desc:
		return SortBy(col, true)
	default:
		return ServerOrder
	}
}
