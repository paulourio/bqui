package sqlmap

import (
	"strings"
	"testing"
)

// TestApartNested: with set operations nested in an operand, text in
// different operands of either operation is apart, and text in one
// operand is not (control).
func TestApartNested(t *testing.T) {
	sql := "(SELECT a FROM p.d.x UNION ALL SELECT a FROM p.d.y) UNION ALL SELECT a FROM p.d.z"

	d, err := Index(sql)
	if err != nil {
		t.Fatal(err)
	}

	at := func(sub string) Span {
		i := int32(strings.Index(sql, sub))

		return Span{i, i + int32(len(sub))}
	}

	x, y, z := at("p.d.x"), at("p.d.y"), at("p.d.z")

	for _, c := range []struct {
		a, b Span
		want bool
	}{
		{x, y, true}, {x, z, true}, {y, z, true}, {x, at("SELECT a FROM p.d.x"), false},
	} {
		if got := d.apart(c.a, c.b); got != c.want {
			t.Errorf("apart(%q, %q) = %v, want %v", sql[c.a.Start:c.a.End], sql[c.b.Start:c.b.End], got, c.want)
		}
	}
}
