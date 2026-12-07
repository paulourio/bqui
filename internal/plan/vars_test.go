package plan

import (
	"reflect"
	"strings"
	"testing"
)

func TestPieces(t *testing.T) {
	t.Parallel()

	v := func(n int, s string) Piece { return Piece{Text: s, Var: n} }
	txt := func(s string) Piece { return Piece{Text: s, Var: NoVar} }

	cases := []struct {
		in   string
		want []Piece
	}{
		{"$1:corpus", []Piece{v(1, "$1"), txt(":corpus")}},
		{"$", []Piece{txt("$")}},
		{"$x", []Piece{txt("$x")}},
		{"$1234567890", []Piece{txt("$1234567890")}},
		{"$123456789", []Piece{v(123456789, "$123456789")}},
		{"$90 := f($1,$2)", []Piece{v(90, "$90"), txt(" := f("), v(1, "$1"), txt(","), v(2, "$2"), txt(")")}},
		{"", nil},
	}
	for _, c := range cases {
		got := Pieces(c.in)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("Pieces(%q) = %+v, want %+v", c.in, got, c.want)
		}

		var b strings.Builder
		for _, p := range got {
			b.WriteString(p.Text)
		}

		if b.String() != c.in {
			t.Errorf("Pieces(%q) concatenates to %q", c.in, b.String())
		}
	}
}

func TestSplitTopLevel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want []string
	}{
		{"$1, $2", []string{"$1", " $2"}},
		{"f($1, $2), $3", []string{"f($1, $2)", " $3"}},
		{"{$301, $300} := $439, $2", []string{"{$301, $300} := $439", " $2"}},
		{"$1 := ARRAY<STRUCT<a INT64, b STRING>>[], $2", []string{"$1 := ARRAY<STRUCT<a INT64, b STRING>>[]", " $2"}},
		{"less($1<$2, 1), $3", []string{"less($1<$2, 1)", " $3"}},
		{"a < b, c > d", []string{"a < b", " c > d"}},
		{"), $1, $2", []string{")", " $1", " $2"}},
		{"$1[0, 1], $2", []string{"$1[0, 1]", " $2"}},
	}
	for _, c := range cases {
		if got := SplitTopLevel(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("SplitTopLevel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func mustStage(t *testing.T, p *Plan, id int64) StageVars {
	t.Helper()

	sv, ok := p.ParseStage(id)
	if !ok {
		t.Fatalf("no stage %d", id)
	}

	return sv
}

func TestParseStageFixture(t *testing.T) {
	t.Parallel()

	p := fixture(t)

	s00 := mustStage(t, p, 0)
	if d := s00.Defs[20]; d.Kind != DefColumn || d.Column != "word" || d.Source != "bigquery-public-data.samples.shakespeare" || d.Step != 0 {
		t.Errorf("S00 $20 = %+v", d)
	}

	if w := s00.Writes["__stage00_output"]; !reflect.DeepEqual(w, []int{20, 21, 22}) {
		t.Errorf("S00 writes = %v", s00.Writes)
	}

	if len(s00.Reads) != 1 || !s00.Reads[0].Table || s00.Reads[0].Stage != -1 {
		t.Errorf("S00 reads = %+v", s00.Reads)
	}

	s02 := mustStage(t, p, 2)
	if d := s02.Defs[20]; d.Kind != DefStageRead || d.From != 0 || d.Source != "__stage00_output" {
		t.Errorf("S02 $20 = %+v", d)
	}

	if d := s02.Defs[254]; d.Kind != DefOtherRead || d.Source != "__BROADCAST0" {
		t.Errorf("S02 $254 = %+v", d)
	}

	if d := s02.Defs[280]; d.Kind != DefExpr || !d.GroupKey || d.Alias != 191 || d.Text != "$280 := $191" {
		t.Errorf("S02 $280 = %+v", d)
	}

	if d := s02.Defs[160]; d.Kind != DefExpr || d.GroupKey || d.Substep != 1 || d.Expr != "SHARD_ARRAY_AGG($190 ORDER BY $192 ASC LIMIT 5)" {
		t.Errorf("S02 $160 = %+v", d)
	}

	s09 := mustStage(t, p, 9)
	if d := s09.Defs[302]; d.Kind != DefExpr || d.Alias != 1 || d.StepKind != "JOIN" {
		t.Errorf("S09 $302 = %+v", d)
	}

	for v, i := range map[int]int{301: 0, 300: 1} {
		if d := s09.Defs[v]; d.Kind != DefUnpack || d.Of != 439 || d.Index != i || d.Raw != "$302 := $1, $303 := $2, {$301, $300} := $439" {
			t.Errorf("S09 $%d = %+v", v, d)
		}
	}

	if d := s09.Defs[353]; d.Kind != DefUnpack || d.Of != 440 || d.Index != 0 {
		t.Errorf("S09 $353 = %+v", d)
	}

	if d := s09.Defs[360]; !d.GroupKey || d.Alias != 352 {
		t.Errorf("S09 $360 = %+v", d)
	}

	if d := s09.Defs[120]; d.Expr != "ARRAY<...>" {
		t.Errorf("S09 $120 = %+v", d)
	}

	// S0A lists its AGGREGATE using $82 before the COMPUTE that defines it.
	s0a := mustStage(t, p, 10)
	if d := s0a.Defs[82]; d.StepKind != "COMPUTE" || d.Kind != DefExpr {
		t.Errorf("S0A $82 = %+v", d)
	}

	if d := s0a.Defs[100]; d.Kind != DefStageRead || d.From != 9 {
		t.Errorf("S0A $100 = %+v", d)
	}

	if st, _ := p.Stage(9); len(s09.Lines) != len(st.Steps) || s09.Lines[0][0][0] != (Piece{Text: "$1", Var: 1}) {
		t.Errorf("S09 lines = %+v", s09.Lines[0])
	}

	if _, ok := p.ParseStage(99); ok {
		t.Error("ParseStage(99) found a stage")
	}
}

func TestParseStageWriteInline(t *testing.T) {
	t.Parallel()

	p := oneStage(Step{Kind: "WRITE", Substeps: []string{"$120, $121 TO __stage00_output BY HASH($120)"}})
	sv := mustStage(t, p, 0)

	if w := sv.Writes["__stage00_output"]; !reflect.DeepEqual(w, []int{120, 121}) {
		t.Errorf("writes = %v", sv.Writes)
	}
}

// oneStage is a plan of stage 0 with steps.
func oneStage(steps ...Step) *Plan {
	return &Plan{Stages: []Stage{{ID: 0, Name: "S00: Input", Steps: steps}}, byID: map[int64]int{0: 0}}
}

func TestParseStageCaps(t *testing.T) {
	t.Parallel()

	// Pieces: one substep per variable, so substep caps stay out of it.
	pieces := func(n int) *Plan {
		var steps []Step

		for len(steps)*MaxSubsteps < n {
			k := min(MaxSubsteps, n-len(steps)*MaxSubsteps)
			subs := make([]string, k)

			for i := range subs {
				subs[i] = "f($7)"
			}

			steps = append(steps, Step{Kind: "FILTER", Substeps: subs})
		}

		return oneStage(steps...)
	}

	for _, n := range []int{MaxStagePieces, MaxStagePieces + 1} {
		sv := mustStage(t, pieces(n), 0)
		if sv.Cut.Pieces != n-MaxStagePieces {
			t.Errorf("%d pieces: cut %d", n, sv.Cut.Pieces)
		}

		last := sv.Lines[len(sv.Lines)-1]
		if lp := last[len(last)-1]; (lp[1].Var == NoVar) != (n > MaxStagePieces) {
			t.Errorf("%d pieces: last piece %+v", n, lp[1])
		}
	}

	defs := func(n int) *Plan {
		subs := make([]string, 0, MaxSubsteps)

		var steps []Step

		for v := range n {
			subs = append(subs, "$"+itoa(v+1)+" := 1")
			if len(subs) == MaxSubsteps || v == n-1 {
				steps = append(steps, Step{Kind: "COMPUTE", Substeps: subs})
				subs = make([]string, 0, MaxSubsteps)
			}
		}

		return oneStage(steps...)
	}

	for _, n := range []int{MaxStageVars, MaxStageVars + 1} {
		sv := mustStage(t, defs(n), 0)
		if len(sv.Defs) != MaxStageVars || sv.Cut.Defs != n-MaxStageVars {
			t.Errorf("%d defs: kept %d, cut %d", n, len(sv.Defs), sv.Cut.Defs)
		}
	}

	long := oneStage(Step{Kind: "COMPUTE", Substeps: []string{"$1 := " + strings.Repeat("x", MaxDefBytes)}})
	if d := mustStage(t, long, 0).Defs[1]; len(d.Text) != MaxDefBytes+len("…") || len(d.Expr) != MaxDefBytes {
		t.Errorf("long def: text %d, expr %d bytes", len(d.Text), len(d.Expr))
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}

	var b []byte
	for ; v > 0; v /= 10 {
		b = append([]byte{byte('0' + v%10)}, b...)
	}

	return string(b)
}

func TestShortNameIsTable(t *testing.T) {
	t.Parallel()

	if ShortName(Stage{Name: "S09: Join+"}) != "S09" || ShortName(Stage{Name: "odd"}) != "odd" {
		t.Error("ShortName")
	}

	for s, want := range map[string]bool{"a.b.c": true, "__stage00_output": false, "__SHUFFLE1": false, "": false} {
		if IsTable(s) != want {
			t.Errorf("IsTable(%q) = %v", s, !want)
		}
	}
}
