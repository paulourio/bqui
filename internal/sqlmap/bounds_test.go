package sqlmap

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

// TestIndexSQLBytes crosses MaxSQLBytes with a control exactly at it.
func TestIndexSQLBytes(t *testing.T) {
	t.Parallel()

	const stmt = "SELECT 1"

	at := stmt + strings.Repeat(" ", MaxSQLBytes-len(stmt))
	if _, err := Index(at); err != nil {
		t.Fatalf("at the limit: %v", err)
	}

	if _, err := Index(at + " "); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the limit: %v, want ErrTooLarge", err)
	}
}

// columns is a statement selecting k columns.
func columns(k int) string {
	var b strings.Builder

	b.WriteString("SELECT ")

	for i := range k {
		if i > 0 {
			b.WriteString(", ")
		}

		b.WriteString("c" + strconv.Itoa(i))
	}

	b.WriteString(" FROM p.d.t")

	return b.String()
}

// TestIndexNodes crosses MaxIndexNodes with a control just under it.
func TestIndexNodes(t *testing.T) {
	t.Parallel()

	// The visits grow linearly with the columns: find the last count under
	// the bound.
	n1 := mustIndex(t, columns(1)).Nodes
	n2 := mustIndex(t, columns(2)).Nodes
	per := n2 - n1
	k := (MaxIndexNodes-n1)/per + 1

	under, err := Index(columns(k))
	if err != nil || under.Cut != CutNone || under.Nodes > MaxIndexNodes {
		t.Fatalf("under: err %v cut %v nodes %d", err, under.Cut, under.Nodes)
	}

	over, err := Index(columns(k + 1))
	if err != nil || over.Cut != CutNodes {
		t.Fatalf("over: err %v cut %v nodes %d", err, over.Cut, over.Nodes)
	}

	if !strings.Contains(over.Cut.String(), "100000") {
		t.Errorf("cut says %q", over.Cut)
	}
}

// nested is a statement whose select item nests k function calls.
func nested(k int) string {
	return "SELECT " + strings.Repeat("f(", k) + "1" + strings.Repeat(")", k)
}

// TestIndexDepth crosses MaxIndexDepth with a control just under it.
func TestIndexDepth(t *testing.T) {
	t.Parallel()

	// Each nested call adds one level to a fixed base.
	base := MaxIndexDepth

	for k := MaxIndexDepth - 10; k <= MaxIndexDepth; k++ {
		d, err := Index(nested(k))
		if err != nil {
			t.Fatalf("nested %d: %v", k, err)
		}

		if d.Cut == CutDepth {
			base = k

			break
		}
	}

	if base == MaxIndexDepth || base == MaxIndexDepth-10 {
		t.Fatalf("the depth cut is not near the bound (%d nested calls)", base)
	}

	if d := mustIndex(t, nested(base-1)); d.Cut != CutNone {
		t.Fatalf("control: cut %v", d.Cut)
	}

	if d, _ := Index(nested(base)); d.Cut != CutDepth {
		t.Fatalf("over: cut %v", d.Cut)
	}
}
