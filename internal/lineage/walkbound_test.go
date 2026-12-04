package lineage

import (
	"sort"
	"strings"
	"testing"
)

// TestWalkDepthBound finds the nesting at which the walk crosses
// MaxWalkDepth: one level less walks the whole tree, and the depth
// stays within the bound.
func TestWalkDepthBound(t *testing.T) {
	cut := func(n int) bool { return parse(nestedSelect(n)).cut == CutDepth }

	// The walk takes a few levels per nesting: 1,000 nestings must cross
	// it, 10 must not.
	if !cut(1000) || cut(10) {
		t.Fatalf("cut at 1000: %v, at 10: %v", cut(1000), cut(10))
	}

	n := sort.Search(1000, cut)

	ok := parse(nestedSelect(n - 1))
	if ok.cut != CutNone || len(ok.units) != 1 || len(ok.units[0].reads) != 1 {
		t.Fatalf("%d nestings: cut %v, units %d", n-1, ok.cut, len(ok.units))
	}

	if over := parse(nestedSelect(n)); over.cut != CutDepth {
		t.Fatalf("%d nestings: cut %v, want CutDepth", n, over.cut)
	}

	t.Logf("the walk crosses MaxWalkDepth at %d nested subqueries", n)
}

// TestWalkerDepthEdge checks the bound itself: depth MaxWalkDepth is
// allowed, one more is the cut.
func TestWalkerDepthEdge(t *testing.T) {
	w := &walker{depth: MaxWalkDepth - 1}
	if !w.in() || w.depth != MaxWalkDepth {
		t.Fatal("the walk could not reach MaxWalkDepth")
	}

	if w.in() || w.stop != CutDepth || w.depth != MaxWalkDepth {
		t.Fatalf("the walk passed MaxWalkDepth: stop %v depth %d", w.stop, w.depth)
	}
}

// TestDeepNesting parses trees far deeper than the walk bound (the
// parser accepts them): the walk stops at the bound without blowing the
// stack.
func TestDeepNesting(t *testing.T) {
	sub := parse(nestedSelect(5000))
	if sub.failed || sub.cut != CutDepth {
		t.Fatalf("5,000 nested subqueries: failed %v cut %v", sub.failed, sub.cut)
	}

	ifs := strings.Repeat("IF TRUE THEN ", 5000) + "SELECT 1;" + strings.Repeat(" END IF;", 5000)
	if f := parse(ifs); f.failed || f.cut != CutDepth {
		t.Fatalf("5,000 nested IFs: failed %v cut %v", f.failed, f.cut)
	}
}

// TestWalkNodesBound: a statement that alone visits more than
// MaxWalkNodes nodes is cut; one under it is not.
func TestWalkNodesBound(t *testing.T) {
	list := func(n int) string {
		return "SELECT " + strings.TrimSuffix(strings.Repeat("(SELECT 1 FROM t),", n), ",")
	}

	small := parse(list(1000))
	if small.cut != CutNone {
		t.Fatalf("1,000 subqueries cut: %v", small.cut)
	}

	per := small.walked / 1000

	under := parse(list(MaxWalkNodes/per - 100))
	if under.cut != CutNone || under.walked > MaxWalkNodes {
		t.Fatalf("under the bound: cut %v walked %d", under.cut, under.walked)
	}

	over := parse(list(MaxWalkNodes/per + 100))
	if over.cut != CutWalk {
		t.Fatalf("over the bound: cut %v walked %d", over.cut, over.walked)
	}
}

// TestWalkedCounts checks the pruned walk on the probe's scripts: the
// count is deterministic and within 2x of the probe's pruned counts (S
// 112, M 1,742, L 13,362).
func TestWalkedCounts(t *testing.T) {
	cases := []struct {
		name       string
		n, ctes    int
		probe      int
		statements []string
	}{
		{name: "S", n: 1, ctes: 3, probe: 112},
		{name: "M", n: 10, ctes: 5, probe: 1742},
		{name: "L", n: 40, ctes: 10, probe: 13362},
	}

	for _, c := range cases {
		walked := 0

		for _, s := range genScript(c.n, c.ctes) {
			f := parse(s)
			if f.failed || f.cut != CutNone {
				t.Fatalf("%s: failed %v cut %v", c.name, f.failed, f.cut)
			}

			if again := parse(s); again.walked != f.walked {
				t.Fatalf("%s: walked %d then %d", c.name, f.walked, again.walked)
			}

			walked += f.walked
		}

		if walked > 2*c.probe {
			t.Errorf("%s walked %d nodes, more than 2x the probe's %d", c.name, walked, c.probe)
		}

		t.Logf("%s: walked %d (probe %d)", c.name, walked, c.probe)
	}
}

// TestStatementSizeBound: a statement over sqlorder.MaxSQLBytes does not
// parse; one of exactly that size does.
func TestStatementSizeBound(t *testing.T) {
	pad := func(n int) string {
		s := "SELECT x FROM t"

		return s + strings.Repeat(" ", n-len(s))
	}

	if f := parse(pad(MaxDocBytes)); f.failed || len(f.units) != 1 || f.units[0].reads[0].name != "t" {
		t.Fatalf("a statement of MaxSQLBytes did not draw t: %+v", f)
	}

	if f := parse(pad(MaxDocBytes + 1)); !f.failed {
		t.Fatal("a statement over MaxSQLBytes parsed")
	}
}

// TestStoredTextBound: names and conditions are cut at MaxText.
func TestStoredTextBound(t *testing.T) {
	long := strings.Repeat("n", 2000)

	f := parse("SELECT x FROM `" + long + "`")
	if got := f.units[0].reads[0].name; got != long[:MaxText]+"…" {
		t.Fatalf("a 2,000-character name kept %d bytes", len(got))
	}

	keep := strings.Repeat("k", MaxText)
	if got := parse("SELECT x FROM `" + keep + "`").units[0].reads[0].name; got != keep {
		t.Fatalf("a %d-byte name was cut to %d", MaxText, len(got))
	}

	cond := "x = '" + long + "'"

	f = parse("IF " + cond + " THEN SELECT 1; END IF")
	if got := f.frames[0].text; len(got) != MaxText+len("…") {
		t.Fatalf("a 2,000-character condition kept %d bytes", len(got))
	}
}
