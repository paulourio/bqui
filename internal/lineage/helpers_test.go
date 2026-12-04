package lineage

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/lsp"
)

// docStmts places each part on its own lines of a fake document, as
// bqpls/statements reports them.
func docStmts(parts ...string) []lsp.StatementInfo {
	out := make([]lsp.StatementInfo, len(parts))
	line := 0

	for i, p := range parts {
		out[i] = lsp.StatementInfo{
			Range: lsp.Range{Start: lsp.Position{Line: line}},
			Kind:  lsp.StatementKindOther,
			Text:  p,
		}
		line += strings.Count(p, "\n") + 1
	}

	return out
}

// split splits a script into statement texts at ";" + newline, unless
// the next line is indented or continues a block (ELSE, END, …).
func split(sql string) []string {
	var out []string

	cont := func(p string) bool {
		if p == "" || p[0] == ' ' || p[0] == '\t' {
			return true
		}

		for _, kw := range []string{"ELSE", "ELSEIF", "END", "WHEN", "EXCEPTION", "UNTIL"} {
			if strings.HasPrefix(p, kw+" ") || p == kw {
				return true
			}
		}

		return false
	}

	for p := range strings.SplitSeq(sql, ";\n") {
		if len(out) > 0 && cont(p) {
			out[len(out)-1] += ";\n" + p

			continue
		}

		out = append(out, p)
	}

	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}

	return out
}

// buildSQL builds the graph of a script whose statements end in ";" and
// a newline, with a fresh Builder, and checks invariants.
func buildSQL(t *testing.T, sql string) Graph {
	t.Helper()

	return buildStmts(t, docStmts(split(sql)...))
}

func buildStmts(t *testing.T, stmts []lsp.StatementInfo) Graph {
	t.Helper()

	var b Builder

	g, err := b.Build(context.Background(), stmts)
	if err != nil {
		t.Fatal(err)
	}

	checkInvariants(t, &g)

	return g
}

// names gives every node and frame a unique display name: its title
// (child nodes as "parent › child"), with "~2", "~3" on repeats.
func names(g *Graph) []string {
	seen := map[string]int{}
	uniq := func(s string) string {
		seen[s]++
		if k := seen[s]; k > 1 {
			return s + "~" + strconv.Itoa(k)
		}

		return s
	}

	nodes := make([]string, len(g.Nodes))
	for i, n := range g.Nodes {
		t := g.Title(i)
		if n.Parent >= 0 {
			t = nodes[n.Parent] + " › " + t
		}

		nodes[i] = uniq(t)
	}

	return nodes
}

// dump is the golden text of g.
func dump(g *Graph) string {
	var b strings.Builder

	nodes := names(g)

	if len(g.Frames) > 0 {
		b.WriteString("frames\n")

		for i, f := range g.Frames {
			fmt.Fprintf(&b, "  F%d ", i)

			if f.Kind == FrameLane {
				b.WriteString("lane ")
			}

			b.WriteString(g.FrameTitle(i))

			if f.Parent >= 0 {
				fmt.Fprintf(&b, " ⊂ F%d", f.Parent)
			}

			b.WriteString("\n")
		}
	}

	b.WriteString("nodes\n")

	for i, n := range g.Nodes {
		b.WriteString("  " + nodes[i])

		if fl := flagText(g, i); fl != "" {
			b.WriteString(" {" + fl + "}")
		}

		if n.Frame >= 0 {
			fmt.Fprintf(&b, " @F%d", n.Frame)
		}

		b.WriteString("\n")
	}

	b.WriteString("edges\n")

	for i := range g.Nodes {
		for _, d := range g.Edges(i) {
			fmt.Fprintf(&b, "  %s -> %s\n", nodes[i], nodes[d])
		}
	}

	nt := g.Notes
	fmt.Fprintf(&b, "notes\n  dynamic %d, unparsed %d, cut ", nt.Dynamic, nt.Unparsed)

	if nt.Cut == CutNone {
		b.WriteString("none\n")
	} else {
		fmt.Fprintf(&b, "%v at %d\n", nt.Cut, nt.CutStmt)
	}

	return b.String()
}

func flagText(g *Graph, i int) string {
	n := g.Nodes[i]

	var fl []string

	if n.Kind == KindVar {
		fl = append(fl, "var")
	}

	if n.Flags&FlagBlock != 0 {
		fl = append(fl, "block")
	}

	if n.Flags&FlagWritten != 0 {
		fl = append(fl, "written")
	}

	if n.Flags&FlagDynamic != 0 {
		fl = append(fl, "dyn")
	}

	if n.Flags&FlagUnknown != 0 {
		fl = append(fl, "?")
	}

	if n.Flags&FlagLoop != 0 {
		var reads []string

		for _, lr := range g.LoopReads {
			if int(lr.Box) == i {
				reads = append(reads, g.Strings[lr.Name])
			}
		}

		fl = append(fl, strings.TrimSpace("↻ "+strings.Join(reads, " ")))
	}

	return strings.Join(fl, ", ")
}

// checkInvariants checks what every graph must hold.
func checkInvariants(t *testing.T, g *Graph) {
	t.Helper()

	if err := invariants(g); err != nil {
		t.Fatalf("%v\n%s", err, dump(g))
	}
}

func invariants(g *Graph) error {
	if err := csrInvariants(g); err != nil {
		return err
	}

	if err := nodeInvariants(g); err != nil {
		return err
	}

	return frameInvariants(g)
}

func csrInvariants(g *Graph) error {
	n := len(g.Nodes)
	if len(g.Out) != n+1 || g.Out[0] != 0 || int(g.Out[n]) != len(g.Adj) {
		return fmt.Errorf("CSR: %d nodes, %d Out, %d Adj", n, len(g.Out), len(g.Adj))
	}

	if n > MaxNodes || len(g.Adj) > MaxEdges {
		return fmt.Errorf("%d nodes, %d edges: over the caps", n, len(g.Adj))
	}

	for i := range n {
		if g.Out[i] > g.Out[i+1] {
			return fmt.Errorf("Out decreases at %d", i)
		}

		es := g.Edges(i)
		for k, d := range es {
			if int(d) <= i || int(d) >= n {
				return fmt.Errorf("edge %d -> %d is not forward", i, d)
			}

			if k > 0 && es[k-1] >= d {
				return fmt.Errorf("edges of %d not sorted or duplicated", i)
			}
		}
	}

	return nil
}

func strOK(g *Graph, i uint32) error {
	if int(i) >= len(g.Strings) {
		return fmt.Errorf("string index %d out of range", i)
	}

	if len(g.Strings[i]) > MaxText+len("…") {
		return fmt.Errorf("string %d has %d bytes", i, len(g.Strings[i]))
	}

	return nil
}

func nodeInvariants(g *Graph) error {
	keys := map[uint64]int{}
	versions := map[nameKey]uint16{}

	for i, n := range g.Nodes {
		if j, ok := keys[n.Key]; ok {
			return fmt.Errorf("nodes %d and %d share key %x", j, i, n.Key)
		}

		keys[n.Key] = i

		if err := strOK(g, n.Name); err != nil {
			return err
		}

		if n.Line < 1 || n.Column < 1 {
			return fmt.Errorf("node %d at %d:%d", i, n.Line, n.Column)
		}

		if n.Parent >= 0 {
			if int(n.Parent) >= i || g.Nodes[n.Parent].Kind != KindBox && g.Nodes[n.Parent].Kind != KindDynamic {
				return fmt.Errorf("node %d has parent %d", i, n.Parent)
			}
		}

		if int(n.Frame) >= len(g.Frames) {
			return fmt.Errorf("node %d in frame %d", i, n.Frame)
		}

		if n.Kind == KindTable || n.Kind == KindTemp {
			k := nameKey{temp: n.Kind == KindTemp, name: g.Strings[n.Name]}
			versions[k]++

			if n.Version != versions[k] {
				return fmt.Errorf("node %d version %d, want %d", i, n.Version, versions[k])
			}
		}
	}

	return nil
}

func frameInvariants(g *Graph) error {
	keys := map[uint64]int{}

	for i, f := range g.Frames {
		if j, ok := keys[f.Key]; ok {
			return fmt.Errorf("frames %d and %d share key %x", j, i, f.Key)
		}

		keys[f.Key] = i

		if int(f.Parent) >= i {
			return fmt.Errorf("frame %d has parent %d", i, f.Parent)
		}

		if f.Kind == FrameLane && (f.Parent < 0 || !g.Frames[f.Parent].Kind.laned()) {
			return fmt.Errorf("lane %d has parent %d", i, f.Parent)
		}

		if err := strOK(g, f.Label); err != nil {
			return err
		}

		if err := strOK(g, f.Text); err != nil {
			return err
		}

		if f.Line < 1 || f.Column < 1 {
			return fmt.Errorf("frame %d at %d:%d", i, f.Line, f.Column)
		}
	}

	for _, lr := range g.LoopReads {
		if int(lr.Box) >= len(g.Nodes) || g.Nodes[lr.Box].Flags&FlagLoop == 0 {
			return fmt.Errorf("loop read on node %d", lr.Box)
		}
	}

	return nil
}
