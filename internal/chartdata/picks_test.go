package chartdata

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestPicksRoundTripEveryEnum(t *testing.T) {
	for k := range Kind(len(kindNames)) {
		for s := range Scale(len(scaleNames)) {
			for o := range Order(len(orderNames)) {
				for a := range Agg(len(aggNames)) {
					for h := range HeatColors(len(heatNames)) {
						p := Picks{Kind: k, X: "day", Y: []string{"revenue"}, Scale: s, Order: o, Agg: a, Heat: h}
						roundTrip(t, p)
					}
				}
			}
		}
	}
}

func roundTrip(t *testing.T, p Picks) {
	t.Helper()

	b, err := p.Encode()
	if err != nil {
		t.Fatalf("Encode(%+v): %v", p, err)
	}

	q, err := Decode(b)
	if err != nil {
		t.Fatalf("Decode(%s): %v", b, err)
	}

	if !q.Equal(p) {
		t.Fatalf("round trip of %+v = %+v", p, q)
	}
}

func TestPicksJSONGolden(t *testing.T) {
	p := Picks{X: "created_at", Y: []string{"total", "order_id"}, Breakdown: "customer.tier"}

	b, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}

	const want = `{"v":1,"type":"line","x":"created_at","y":["total","order_id"],"breakdown":"customer.tier",` +
		`"scale":"linear","order":"x-asc","agg":"sum","heat":"min-avg-max"}`
	if string(b) != want {
		t.Fatalf("Encode =\n%s\nwant\n%s", b, want)
	}

	p.Breakdown, p.Y = "", nil

	b, _ = p.Encode()
	if strings.Contains(string(b), "breakdown") || !strings.Contains(string(b), `"y":[]`) {
		t.Fatalf("no breakdown, no Y: %s", b)
	}

	// Names are stored as they are, without HTML escapes.
	p.X = "a<b>&c"
	if b, _ = p.Encode(); !strings.Contains(string(b), `"x":"a<b>&c"`) {
		t.Fatalf("escaped name: %s", b)
	}
}

func TestDecodeLenient(t *testing.T) {
	p, err := Decode([]byte(`{"v":1,"type":"pie","x":"d","y":["r"],"scale":"cubic","order":"?","agg":"median","heat":"x","extra":{"a":1}}`))
	if err != nil {
		t.Fatal(err)
	}

	if want := (Picks{X: "d", Y: []string{"r"}}); !p.Equal(want) {
		t.Fatalf("unknown values = %+v, want defaults %+v", p, want)
	}

	p, err = Decode([]byte(`{"v":1,"type":"heatmap","agg":"count","order":"y-desc","heat":"percentiles","scale":"log10"}`))
	if err != nil || p.Kind != Heatmap || p.Agg != Count || p.Order != YDesc || p.Heat != GradientPercentiles || p.Scale != Log10 {
		t.Fatalf("Decode = %+v, %v", p, err)
	}
}

func TestDecodeRefuses(t *testing.T) {
	cases := []struct {
		in   string
		want error
	}{
		{`{"v":2,"type":"line"}`, ErrPicksVersion},
		{`{"v":2,"y":{"not":"a list"}}`, ErrPicksVersion},
		{`{"type":"line"}`, ErrPicksVersion},
		{`{"v":1,"y":"revenue"}`, ErrBadPicks},
		{`{"v":1,"y":["a","a"]}`, ErrBadPicks},
		{`not json`, ErrBadPicks},
		{``, ErrBadPicks},
	}

	for _, c := range cases {
		if _, err := Decode([]byte(c.in)); !errors.Is(err, c.want) {
			t.Errorf("Decode(%s) = %v, want %v", c.in, err, c.want)
		}
	}
}

func yNames(n int) []string {
	ys := make([]string, n)
	for i := range ys {
		ys[i] = fmt.Sprintf("y%02d", i)
	}

	return ys
}

func TestPicksYLimit(t *testing.T) {
	ok := Picks{X: "x", Y: yNames(MaxY)}
	roundTrip(t, ok)

	over := Picks{X: "x", Y: yNames(MaxY + 1)}
	if err := over.Validate(); !errors.Is(err, ErrTooManyY) {
		t.Fatalf("Validate(33 Y) = %v", err)
	}

	if _, err := over.Encode(); !errors.Is(err, ErrTooManyY) {
		t.Fatalf("Encode(33 Y) = %v", err)
	}

	stored := `{"v":1,"y":["` + strings.Join(yNames(MaxY+1), `","`) + `"]}`
	if _, err := Decode([]byte(stored)); !errors.Is(err, ErrTooManyY) {
		t.Fatalf("Decode(33 Y) = %v", err)
	}
}

func TestPicksNameLimit(t *testing.T) {
	long := strings.Repeat("n", MaxNameBytes)
	for _, p := range []Picks{{X: long}, {Breakdown: long}, {Y: []string{long}}} {
		roundTrip(t, p)
	}

	longer := long + "n"
	for _, p := range []Picks{{X: longer}, {Breakdown: longer}, {Y: []string{"a", longer}}} {
		if _, err := p.Encode(); !errors.Is(err, ErrNameTooLong) {
			t.Errorf("Encode(%d-byte name) = %v", len(longer), err)
		}
	}

	if _, err := Decode([]byte(`{"v":1,"x":"` + longer + `"}`)); !errors.Is(err, ErrNameTooLong) {
		t.Fatalf("Decode(long name) = %v", err)
	}
}

// TestPicksNameUTF8: a column name that is not valid UTF-8 would not
// survive JSON, so Encode refuses it; a valid name of MaxNameBytes
// multi-byte runes round-trips (control).
func TestPicksNameUTF8(t *testing.T) {
	bad := strings.Repeat("\xff", MaxNameBytes)
	for _, p := range []Picks{{X: bad}, {Breakdown: bad}, {Y: []string{"a", bad}}, {X: "ok\xffok"}} {
		if _, err := p.Encode(); !errors.Is(err, ErrBadPicks) {
			t.Errorf("Encode(invalid UTF-8 name) = %v, want ErrBadPicks", err)
		}
	}

	good := strings.Repeat("é", MaxNameBytes/2)
	for _, p := range []Picks{{X: good}, {Breakdown: good}, {Y: []string{good}}} {
		roundTrip(t, p)
	}
}

// picksOfSize are picks whose stored form is exactly n bytes.
func picksOfSize(t *testing.T, n int) Picks {
	t.Helper()

	p := Picks{X: "x", Breakdown: "b", Y: yNames(MaxY)}

	b, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}

	need := n - len(b)
	grow := func(s string) string {
		k := min(need, MaxNameBytes-len(s))
		need -= k

		return s + strings.Repeat("z", k)
	}

	p.X, p.Breakdown = grow(p.X), grow(p.Breakdown)
	for i := range p.Y {
		p.Y[i] = grow(p.Y[i])
	}

	if need != 0 {
		t.Fatalf("cannot reach %d bytes", n)
	}

	return p
}

func TestPicksSizeLimit(t *testing.T) {
	ok := picksOfSize(t, MaxPicksBytes)

	b, err := ok.Encode()
	if err != nil || len(b) != MaxPicksBytes {
		t.Fatalf("Encode at the cap = %d bytes, %v", len(b), err)
	}

	roundTrip(t, ok)

	over := picksOfSize(t, MaxPicksBytes+1)
	if _, err := over.Encode(); !errors.Is(err, ErrPicksTooLarge) {
		t.Fatalf("Encode over the cap = %v", err)
	}

	// Decode refuses before parsing: over-long input that is not even
	// JSON reports the size, not a parse error.
	junk := []byte(strings.Repeat("{", MaxPicksBytes+1))
	if _, err := Decode(junk); !errors.Is(err, ErrPicksTooLarge) {
		t.Fatalf("Decode over the cap = %v", err)
	}

	if _, err := Decode(junk[:MaxPicksBytes]); !errors.Is(err, ErrBadPicks) {
		t.Fatalf("control: Decode at the cap = %v, want a parse error", err)
	}
}

func TestPicksValidateOptions(t *testing.T) {
	for _, p := range []Picks{{Kind: 4}, {Scale: 3}, {Order: 4}, {Agg: 5}, {Heat: 2}} {
		if err := p.Validate(); !errors.Is(err, ErrBadPicks) {
			t.Errorf("Validate(%+v) = %v", p, err)
		}
	}

	if Kind(9).String() != "9" || Stacked.String() != "stacked" {
		t.Fatal("Kind.String")
	}
}

func TestPicksEqual(t *testing.T) {
	a := Picks{X: "x", Y: []string{"a", "b"}}
	if !a.Equal(Picks{X: "x", Y: []string{"a", "b"}}) || a.Equal(Picks{X: "x", Y: []string{"b", "a"}}) {
		t.Fatal("Equal on Y order")
	}

	if !(Picks{}).Equal(Picks{Y: []string{}}) {
		t.Fatal("nil and empty Y differ")
	}

	if a.Equal(Picks{X: "x", Y: []string{"a", "b"}, Agg: Count}) {
		t.Fatal("Equal ignores Agg")
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"v":1,"type":"line","x":"created_at","y":["total","order_id"],"breakdown":"customer.tier","scale":"linear","order":"x-asc","agg":"sum","heat":"min-avg-max"}`))
	f.Add([]byte(`{"v":1,"type":"bar","y":[]}`))
	f.Add([]byte(`{"v":1,"x":" é�"}`))
	f.Add([]byte(`{"v":2}`))

	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := Decode(b)
		if err != nil {
			return
		}

		enc, err := p.Encode()
		if errors.Is(err, ErrPicksTooLarge) {
			return // escapes and replaced invalid UTF-8 can grow the text
		}

		if err != nil {
			t.Fatalf("re-encode of %+v: %v", p, err)
		}

		q, err := Decode(enc)
		if err != nil || !q.Equal(p) {
			t.Fatalf("re-decode of %s = %+v, %v; want %+v", enc, q, err, p)
		}
	})
}

func TestLegendPicks(t *testing.T) {
	for pos := LegendAutomatic; pos <= LegendHidden; pos++ {
		roundTrip(t, Picks{Legend: pos, X: "month", Y: []string{"count"}})
		roundTrip(t, Picks{Legend: pos, AutoColumns: true})
	}
	for _, input := range []string{`{"v":1}`, `{"v":1,"legend":"unknown"}`} {
		got, err := Decode([]byte(input))
		if err != nil || got.Legend != LegendAutomatic {
			t.Errorf("Decode(%s) = %+v, %v", input, got, err)
		}
	}
	if _, err := (Picks{Legend: LegendHidden + 1}).Encode(); !errors.Is(err, ErrBadPicks) {
		t.Errorf("invalid legend: %v", err)
	}

	pk := Picks{Legend: LegendInsideTopLeft, AutoColumns: true}
	for _, name := range []string{"month", "year"} {
		r := Resolve(&pk, columns(name+":DATE", "count:INT64"))
		if !r.Auto || r.Picks.AutoColumns || r.Picks.X != name || r.Picks.Legend != pk.Legend {
			t.Fatalf("automatic columns with explicit legend: %+v", r)
		}
	}
}

func TestTitlePicks(t *testing.T) {
	// Round-trip chart title, legend title and hide flag (both explicit and auto columns).
	for _, p := range []Picks{
		{Title: "Revenue by Tier", LegendTitle: "Tier", X: "day", Y: []string{"total"}},
		{Title: "Revenue", HideLegendTitle: true, X: "day", Y: []string{"total"}},
		{Title: "Auto Chart", LegendTitle: "Group", Legend: LegendTop, AutoColumns: true},
		{HideLegendTitle: true, AutoColumns: true},
	} {
		roundTrip(t, p)
	}

	// Display options keep AutoColumns from pinning columns across different schemas.
	pk := Picks{Title: "Overview", LegendTitle: "Segment", HideLegendTitle: false, Legend: LegendBottom, AutoColumns: true}
	for _, name := range []string{"month", "year"} {
		r := Resolve(&pk, columns(name+":DATE", "count:INT64"))
		if !r.Auto || r.Picks.AutoColumns || r.Picks.X != name || !r.Picks.SameDisplay(pk) {
			t.Fatalf("automatic columns with titles: %+v", r)
		}
	}

	// EffectiveLegendTitle precedence: hidden > custom > default.
	if got := (Picks{}).EffectiveLegendTitle("Country"); got != "Country" {
		t.Errorf("default legend title = %q", got)
	}

	if got := (Picks{LegendTitle: "Market"}).EffectiveLegendTitle("Country"); got != "Market" {
		t.Errorf("custom legend title = %q", got)
	}

	if got := (Picks{LegendTitle: "Market", HideLegendTitle: true}).EffectiveLegendTitle("Country"); got != "" {
		t.Errorf("hidden legend title = %q", got)
	}

	// CleanTitle normalization and byte cap (control at MaxTitleBytes, refused at MaxTitleBytes+1).
	if got, err := CleanTitle("  Revenue\nby\tTier\u2028 "); err != nil || got != "Revenue by Tier" {
		t.Fatalf("CleanTitle normalized = %q, %v", got, err)
	}

	if got, err := CleanTitle("   \t\n  "); err != nil || got != "" {
		t.Fatalf("CleanTitle blank = %q, %v", got, err)
	}

	atCap := strings.Repeat("é", MaxTitleBytes/2) // two bytes per rune, exact MaxTitleBytes
	if got, err := CleanTitle("  " + atCap + "  "); err != nil || got != atCap {
		t.Fatalf("CleanTitle at cap = %q, %v", got, err)
	}

	overCap := atCap + "x"
	if _, err := CleanTitle(overCap); !errors.Is(err, ErrTitleTooLong) {
		t.Fatalf("CleanTitle over cap = %v, want %v", err, ErrTitleTooLong)
	}

	for _, p := range []Picks{{Title: atCap}, {LegendTitle: atCap}} {
		roundTrip(t, p)
	}

	for _, p := range []Picks{{Title: overCap}, {LegendTitle: overCap}} {
		if _, err := p.Encode(); !errors.Is(err, ErrTitleTooLong) {
			t.Errorf("Encode over-long title = %v, want %v", err, ErrTitleTooLong)
		}
	}

	for _, raw := range []string{
		`{"v":1,"title":"` + overCap + `"}`,
		`{"v":1,"legend_title":"` + overCap + `"}`,
	} {
		if _, err := Decode([]byte(raw)); !errors.Is(err, ErrTitleTooLong) {
			t.Errorf("Decode over-long title = %v, want %v", err, ErrTitleTooLong)
		}
	}

	// Decode normalizes whitespace/control characters in stored titles.
	got, err := Decode([]byte(`{"v":1,"title":"  Hello\nWorld ","legend_title":"\tTier\t"}`))
	if err != nil || got.Title != "Hello World" || got.LegendTitle != "Tier" {
		t.Fatalf("Decode normalized titles = %+v, %v", got, err)
	}

	// Equal distinguishes each display field.
	base := Picks{X: "x", Y: []string{"y"}}
	for _, diff := range []Picks{
		{X: "x", Y: []string{"y"}, Title: "T"},
		{X: "x", Y: []string{"y"}, LegendTitle: "L"},
		{X: "x", Y: []string{"y"}, HideLegendTitle: true},
	} {
		if base.Equal(diff) || base.SameDisplay(diff) || diff.IsDefaultDisplay() {
			t.Errorf("base vs %+v should differ", diff)
		}
	}

	if !base.IsDefaultDisplay() {
		t.Error("base should have default display")
	}
}
