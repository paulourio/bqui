package lineage

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTitle(t *testing.T) {
	g := Graph{
		Strings: []string{"agg", "INSERT INTO agg", "t", "<Result 4>", "+12 more", "daily", "SELECT", "CALL p.proc", "<Result>"},
		Nodes: []Node{
			{Kind: KindTable, Name: 0, Version: 1, Flags: FlagWritten},
			{Kind: KindTable, Name: 0, Version: 2},
			{Kind: KindTemp, Name: 2, Version: 1},
			{Kind: KindTemp, Name: 2, Version: 3},
			{Kind: KindBox, Name: 1, Stmt: 3},
			{Kind: KindResult, Name: 3, Stmt: 4},
			{Kind: KindMore, Name: 4},
			{Kind: KindCTE, Name: 5},
			{Kind: KindFinal, Name: 6},
			{Kind: KindDynamic, Name: 7, Stmt: 9},
			{Kind: KindResult, Name: 8, Stmt: 10},
		},
	}

	want := []string{"agg", "agg #2", "temp t", "temp t #3", "3 · INSERT INTO agg", "<Result 4>", "+12 more", "daily", "SELECT", "9 · CALL p.proc", "<Result>"}

	for i, w := range want {
		if got := g.Title(i); got != w {
			t.Errorf("Title(%d) = %q, want %q", i, got, w)
		}
	}
}

func TestTitleCut(t *testing.T) {
	long := strings.Repeat("é", 200)
	g := Graph{Strings: []string{long}, Nodes: []Node{{Kind: KindTable, Name: 0, Version: 1}}}

	got := g.Title(0)
	if n := utf8.RuneCountInString(got); n != MaxLabel {
		t.Fatalf("Title has %d runes, want %d: %q", n, MaxLabel, got)
	}

	if !strings.HasSuffix(got, "…") {
		t.Fatalf("Title %q does not end in an ellipsis", got)
	}
}

func TestFrameTitle(t *testing.T) {
	g := Graph{
		Strings: []string{"IF", "full", "WHILE", strings.Repeat("x < ", 20) + "1", "ELSE", ""},
		Frames: []Frame{
			{Label: 0, Text: 1, Kind: FrameIf},
			{Label: 2, Text: 3, Kind: FrameLoop, Flags: FrameCut},
			{Label: 4, Text: 5, Kind: FrameLane},
		},
	}

	cases := []string{
		"IF full",
		"WHILE " + strings.Repeat("x < ", 10)[:MaxCondition-1] + "… · deeper blocks merged",
		"ELSE",
	}

	for i, w := range cases {
		if got := g.FrameTitle(i); got != w {
			t.Errorf("FrameTitle(%d) = %q, want %q", i, got, w)
		}
	}
}

func TestShorten(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"abc", 3, "abc"},
		{"abcd", 3, "ab…"},
		{"  a \n\t b  ", 10, "a b"},
		{"a  b", 10, "a b"},
		{"ééé", 3, "ééé"},
		{"éééé", 3, "éé…"},
		{"😀😀😀😀", 2, "😀…"},
		{strings.Repeat("a", 80), 80, strings.Repeat("a", 80)},
		{strings.Repeat("a", 81), 80, strings.Repeat("a", 79) + "…"},
		{"x", 0, ""},
	}

	for _, c := range cases {
		if got := Shorten(c.in, c.n); got != c.want {
			t.Errorf("Shorten(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestCutText(t *testing.T) {
	under := strings.Repeat("a", MaxText)
	if got := cutText(under); got != under {
		t.Fatalf("a %d-byte text was cut", MaxText)
	}

	// A 2-byte rune straddles the bound: the cut goes back to its start.
	over := strings.Repeat("a", MaxText-1) + "é" + "tail"

	got := cutText(over)
	if want := strings.Repeat("a", MaxText-1) + "…"; got != want {
		t.Fatalf("cutText cut at %d bytes, want %d", len(got), len(want))
	}

	if !utf8.ValidString(got) || len(got) > MaxText+len("…") {
		t.Fatalf("cutText gave %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
}

func TestCutString(t *testing.T) {
	cases := map[Cut]string{
		CutNone:     "no limit",
		CutLive:     "the 256 KiB live limit",
		CutDocBytes: "the 1 MiB document limit",
		CutWalk:     "the 100,000-node walk limit",
		CutDepth:    "the 1,000-level nesting limit",
		CutNodes:    "the 2,000-node limit",
		CutEdges:    "the 4,000-edge limit",
		CutFrames:   "the 500-frame limit",
	}

	for c, want := range cases {
		if got := c.String(); got != want {
			t.Errorf("Cut(%d).String() = %q, want %q", c, got, want)
		}
	}
}

func TestHasherSeparatesFields(t *testing.T) {
	keys := map[uint64]string{}

	add := func(name string, h hasher) {
		if prev, ok := keys[h.sum()]; ok {
			t.Fatalf("%s and %s share a key", prev, name)
		}

		keys[h.sum()] = name
	}

	add("ab|c", newHasher(1).str("ab").str("c"))
	add("a|bc", newHasher(1).str("a").str("bc"))
	add("kind 2", newHasher(2).str("ab").str("c"))
	add("int 1", newHasher(1).int(1))
	add("int 256", newHasher(1).int(256))
	add("u64 1", newHasher(1).u64(1))
}

func TestI32(t *testing.T) {
	if i32(1<<40) != 1<<31-1 || i32(-(1<<40)) != -1<<31 || i32(7) != 7 {
		t.Fatal("i32 does not clamp")
	}
}
