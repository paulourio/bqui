package plan

import (
	"bytes"
	_ "embed"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/layout.golden from the current layout")

// goldenData is embedded because the test Mac runs test binaries
// without their testdata folders.
//
//go:embed testdata/layout.golden
var goldenData string

// goldenCase is one plan laid out at one interface size.
type goldenCase struct {
	name string
	plan *Plan
	pt   float64 // interface size; the scale is pt/13
}

func goldenCases(t *testing.T) []goldenCase {
	t.Helper()

	cases := []goldenCase{
		{"fixture@13", fixture(t), 13},
		{"fixture@18", fixture(t), 18},
		{"synthetic200@13", synthetic(200), 13},
		{"chain200@13", chainPlan(200), 13},
	}

	for i, n := range []int{30, 60, 90, 120, 150} {
		cases = append(cases, goldenCase{fmt.Sprintf("random%d@13", i), randomPlan(uint64(i+1), n), 13})
	}

	return cases
}

// TestLayoutGolden pins the Execution graph's layouts: layers, orders,
// coordinates, edges and crossings. At 13 pt every value must match
// exactly; at other sizes the structure must match exactly and the
// coordinates within 1e-9 pt, because a layout that sums sizes rounds
// differently from one that multiplies them. The golden plans are small;
// coordTolerance in layout_ref_test.go bounds the difference at the caps.
func TestLayoutGolden(t *testing.T) {
	t.Parallel()

	var got bytes.Buffer
	for _, c := range goldenCases(t) {
		writeGolden(&got, c)
	}

	if *update {
		if err := os.WriteFile(filepath.Join("testdata", "layout.golden"), got.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}

	compareGolden(t, goldenData, got.String())
}

func writeGolden(w *bytes.Buffer, c goldenCase) {
	f := func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	l := c.plan.LayoutAt(c.pt / 13)

	fmt.Fprintf(w, "case %s\n", c.name)
	fmt.Fprintf(w, "size %s %s node %s %s\n", f(l.Width), f(l.Height), f(l.NodeW), f(l.NodeH))

	for i, ids := range l.Layers {
		fmt.Fprintf(w, "layer %d", i)

		for _, id := range ids {
			fmt.Fprintf(w, " %d", id)
		}

		fmt.Fprintln(w)
	}

	ids := make([]int64, 0, len(l.Nodes))
	for id := range l.Nodes {
		ids = append(ids, id)
	}

	slices.Sort(ids)

	for _, id := range ids {
		n := l.Nodes[id]
		fmt.Fprintf(w, "node %d %d %d %s %s\n", n.ID, n.Layer, n.Order, f(n.X), f(n.Y))
	}

	for _, e := range l.Edges {
		fmt.Fprintf(w, "edge %d %d %s %s %s %s\n", e.From, e.To, f(e.A.X), f(e.A.Y), f(e.B.X), f(e.B.Y))
	}

	fmt.Fprintf(w, "crossings %d\n", c.plan.Crossings(l.Layers))
}

// compareGolden compares line by line and token by token. Tokens that
// hold a fraction or an exponent are coordinates; they may differ by
// 1e-9 in cases whose name does not end in @13.
func compareGolden(t *testing.T, want, got string) {
	t.Helper()

	wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
	if len(wl) != len(gl) {
		t.Errorf("golden has %d lines, layout has %d", len(wl), len(gl))
	}

	tol, errs := 0.0, 0

	for i := range min(len(wl), len(gl)) {
		if name, ok := strings.CutPrefix(wl[i], "case "); ok {
			tol = 1e-9
			if strings.HasSuffix(name, "@13") {
				tol = 0
			}
		}

		if !sameGoldenLine(wl[i], gl[i], tol) {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, gl[i], wl[i])

			if errs++; errs == 20 {
				t.Fatal("too many differences")
			}
		}
	}
}

func sameGoldenLine(want, got string, tol float64) bool {
	wf, gf := strings.Fields(want), strings.Fields(got)
	if len(wf) != len(gf) {
		return false
	}

	for i := range wf {
		if wf[i] == gf[i] {
			continue
		}

		a, errA := strconv.ParseFloat(wf[i], 64)
		b, errB := strconv.ParseFloat(gf[i], 64)

		if errA != nil || errB != nil || !strings.ContainsAny(wf[i]+gf[i], ".e") || math.Abs(a-b) > tol {
			return false
		}
	}

	return true
}

// chainPlan is a chain of n stages, each reading the one before.
func chainPlan(n int) *Plan {
	p := &Plan{byID: map[int64]int{}, Insights: map[int64][]string{}}

	for i := range n {
		s := Stage{ID: int64(i)}
		if i > 0 {
			s.Inputs = []int64{int64(i - 1)}
		}

		p.byID[s.ID] = len(p.Stages)
		p.Stages = append(p.Stages, s)
	}

	return p
}

// randomPlan is a seeded acyclic plan of n stages: stage IDs are
// shuffled, the stage list is not in topological order, inputs are
// distinct and mostly come from nearby ranks, a few come from far back
// (long edges), a few name stages that do not exist, and some stages are
// isolated.
func randomPlan(seed uint64, n int) *Plan {
	r := rand.New(rand.NewPCG(seed, 0x6c61796f7574))
	p := &Plan{byID: map[int64]int{}, Insights: map[int64][]string{}}

	ids := r.Perm(4 * max(n, 1))[:n] // stage ID by rank
	order := r.Perm(n)               // rank of each listed stage

	for _, rank := range order {
		s := Stage{ID: int64(ids[rank])}

		fanIn := 0
		if rank > 0 && r.IntN(10) > 0 {
			fanIn = r.IntN(5)
		}

		for range fanIn {
			from := rank - 1 - r.IntN(min(rank, 6))
			if r.IntN(8) == 0 {
				from = r.IntN(rank) // long edge
			}

			if in := int64(ids[from]); !slices.Contains(s.Inputs, in) {
				s.Inputs = append(s.Inputs, in)
			}
		}

		if r.IntN(12) == 0 {
			s.Inputs = append(s.Inputs, -1-int64(r.IntN(100))) // missing stage
		}

		p.byID[s.ID] = len(p.Stages)
		p.Stages = append(p.Stages, s)
	}

	return p
}
