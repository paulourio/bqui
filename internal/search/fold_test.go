package search

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// referenceFold is the unoptimized canonical specification: NFD decomposition,
// strip all unicode.Mn combining marks, then apply FoldRune.
func referenceFold(s string) string {
	nfd := norm.NFD.String(s)
	var b strings.Builder
	for _, r := range nfd {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(FoldRune(r))
	}
	return b.String()
}

func TestFoldMatchesReferenceAcrossAllUnicode(t *testing.T) {
	t.Parallel()
	var buf [utf8.UTFMax]byte
	var rbuf [8]rune
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		n := utf8.EncodeRune(buf[:], r)
		s := string(buf[:n])
		want := referenceFold(s)

		if got := Fold(s); got != want {
			t.Fatalf("Fold(U+%04X %q) = %q, want %q", r, s, got, want)
		}
		gotRunes := AppendFoldRune(rbuf[:0], r)
		if got := string(gotRunes); got != want {
			t.Fatalf("AppendFoldRune(U+%04X %q) = %q, want %q", r, s, got, want)
		}
	}
}

func TestFoldAccentExamples(t *testing.T) {
	t.Parallel()
	pairs := [][2]string{
		{"não", "nao"},
		{"NÃO", "nao"},
		{"na\u0303o", "não"}, // NFD vs NFC
		{"descrição", "descricao"},
		{"cartão", "cartao"},
		{"São Paulo", "sao paulo"},
		{"café", "cafe"},
		{"cafe\u0301", "CAFE"},
		{"naïve", "naive"},
		{"résumé", "resume"},
		{"München", "munchen"},
		{"avaliação", "avaliacao"},
		{"İ", "i"},
		{"Kelvin", "kelvin"},
		{"ſame", "same"},
		{"Σ σ ς", "σ Σ Σ"},
		{"한글", norm.NFD.String("한글")},
	}
	for _, p := range pairs {
		a, b := Fold(p[0]), Fold(p[1])
		if a != b {
			t.Errorf("Fold(%q) = %q != Fold(%q) = %q", p[0], a, p[1], b)
		}
		if !ContainsFold(p[0], p[1]) {
			t.Errorf("ContainsFold(%q, %q) = false", p[0], p[1])
		}
		if !ContainsFold(p[1], p[0]) {
			t.Errorf("ContainsFold(%q, %q) = false", p[1], p[0])
		}
	}
}

func TestFoldASCIIUppercaseZeroAlloc(t *testing.T) {
	s := "ALREADY_UPPER_123"
	allocs := testing.AllocsPerRun(100, func() {
		if got := Fold(s); got != s {
			t.Fatalf("got %q, want %q", got, s)
		}
	})
	if allocs != 0 {
		t.Fatalf("Fold(%q) allocated %.1f times, want 0", s, allocs)
	}
}

func TestMatchAccentInsensitive(t *testing.T) {
	t.Parallel()
	rows := map[string]mapRow{
		"pt":     {"sql": "SELECT descrição FROM cartão_crédito WHERE cidade = 'São Paulo'", "job": "bqui_1", "user": "joão", "state": "done"},
		"nfd":    {"sql": "SELECT descric\u0327a\u0303o", "job": "bqui_2", "user": "maria", "state": "done"},
		"ascii":  {"sql": "SELECT descricao FROM cartao_credito", "job": "bqui_3", "user": "joao", "state": "done"},
		"others": {"sql": "SELECT 1", "job": "bqui_4", "user": "ana", "state": "error"},
	}
	order := []string{"pt", "nfd", "ascii", "others"}
	tests := []struct {
		query string
		want  []string
	}{
		{"descricao", []string{"pt", "nfd", "ascii"}},
		{"descrição", []string{"pt", "nfd", "ascii"}},
		{"DESCRICAO", []string{"pt", "nfd", "ascii"}},
		{"cartao", []string{"pt", "ascii"}},
		{"cartão", []string{"pt", "ascii"}},
		{`"sao paulo"`, []string{"pt"}},
		{"user:joao", []string{"pt", "ascii"}},
		{"user:joão", []string{"pt", "ascii"}},
		{"descricao -cartao", []string{"nfd"}},
		{"descricao -cartão", []string{"nfd"}},
	}
	for _, tc := range tests {
		q := Parse(tc.query, testSchema)
		var got []string
		for _, name := range order {
			if q.Match(rows[name]) {
				got = append(got, name)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("Match(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestContainsFoldStreamingEquivalence(t *testing.T) {
	t.Parallel()
	haystacks := []string{
		"avaliação",
		"prefix avaliação suffix",
		"a\u0301b",
		"a\u0301\u0302xab",
		"prefix " + strings.Repeat("São_Paulo_líquido_", 80) + " target_metric",
		strings.Repeat("αβγδεζηθικλμνξοπρστυφχψω", 40) + "ΣΩ",
		strings.Repeat("SELECT col FROM tbl -- não\n", 300),
		"한글데이터베이스검색",
	}
	needles := []string{
		"a", "b", "ab", "ax", "avaliacao", "avaliação", "sao_paulo", "são_paulo",
		"TARGET_METRIC", "liquido_sao", "σω", "αβγ", "zzz_absent", "한글", "데이터", "ß",
	}
	for _, h := range haystacks {
		fh := Fold(h)
		for _, n := range needles {
			want := strings.Contains(fh, Fold(n))
			if got := ContainsFold(h, n); got != want {
				t.Fatalf("ContainsFold(%q, %q) = %v, want %v", h, n, got, want)
			}
			q := Parse(n, testSchema)
			if got := q.Match(mapRow{"sql": h}); got != want {
				t.Fatalf("Query(%q).Match = %v, want %v", n, got, want)
			}
		}
	}
}

func TestQueryMatchNonASCIIZeroAlloc(t *testing.T) {
	mixed64K := "-- São Paulo\n" + strings.Repeat("SELECT customer_id, order_amount FROM analytics.orders WHERE status = 'PAID'\n", 850)
	densePT := strings.Repeat("valor_liquido NUMERIC Valor líquido após dedução de impostos em São Paulo (não cancelado)\n", 100)
	rowMixed := mapRow{"sql": mixed64K}
	rowPT := mapRow{"sql": densePT}

	for _, query := range []string{"absent_needle", "são", "order_amount", "αβγ_absent"} {
		q := Parse(query, testSchema)
		if a := testing.AllocsPerRun(50, func() { _ = q.Match(rowMixed) }); a != 0 {
			t.Fatalf("Query(%q).Match(mixed64K) allocs = %.1f, want 0", query, a)
		}
		if a := testing.AllocsPerRun(50, func() { _ = q.Match(rowPT) }); a != 0 {
			t.Fatalf("Query(%q).Match(densePT) allocs = %.1f, want 0", query, a)
		}
	}
	if a := testing.AllocsPerRun(50, func() { _ = ContainsFold(mixed64K, "absent_needle") }); a != 0 {
		t.Fatalf("ContainsFold(mixed64K) allocs = %.1f, want 0", a)
	}
}

// foldDiffAtoms are the non-ASCII and edge-case pieces the differential test
// mixes into random haystacks: combining marks, U+0344, dotted and dotless i,
// ß, final and plain sigma, Hangul, a ligature, U+1F87, Kelvin and long s,
// emoji, and invalid or truncated UTF-8.
var foldDiffAtoms = []string{
	"a", "b", "x", "z", "_", " ", "\n", "A", "B", "Z", "@", "`", "{", "[",
	"é", "É", "ã", "ç", "ß", "ø", "Æ", "ÿ",
	"́", "̂", "̈́", "İ", "ı",
	"α", "Σ", "ς", "σ", "한", "글", "ﬁ", "ᾇ",
	"\xff", "\xc3", "\xe2\x82", "\U0001F600", "K", "ſ",
}

// foldDiffString returns n pieces: on average one in every sparse is an atom
// from foldDiffAtoms, the rest ASCII.
func foldDiffString(r *rand.Rand, n, sparse int) string {
	var b strings.Builder
	for range n {
		if r.IntN(sparse) == 0 {
			b.WriteString(foldDiffAtoms[r.IntN(len(foldDiffAtoms))])
		} else {
			b.WriteByte("abxzAB_ "[r.IntN(8)])
		}
	}
	return b.String()
}

// foldDiffNeedle picks a random short needle, a slice of h, or a needle
// around maxStreamNeedle bytes.
func foldDiffNeedle(r *rand.Rand, h string, sparse int) string {
	switch r.IntN(4) {
	case 0:
		return foldDiffString(r, 1+r.IntN(6), sparse)
	case 1, 2:
		if h == "" {
			return "a"
		}
		i := r.IntN(len(h))
		return h[i : i+1+r.IntN(min(len(h)-i, 300))]
	default:
		return foldDiffString(r, 250+r.IntN(12), sparse)
	}
}

// referenceContainsFold is the specification ContainsFold streams:
// strings.Contains over the whole folded haystack.
func referenceContainsFold(h, n string) bool {
	if n == "" {
		return true
	}
	fn := Fold(n)
	if fn == "" {
		return containsFoldRaw(h, n)
	}
	return strings.Contains(Fold(h), fn)
}

// TestContainsFoldMatchesFold compares ContainsFold and Query.Match with
// strings.Contains(Fold(h), Fold(n)) on random inputs at dense, 1/20 and
// 1/200 non-ASCII densities. Every 50th haystack is long enough to cross the
// stream window's compaction point.
func TestContainsFoldMatchesFold(t *testing.T) {
	schema := Schema{Default: []string{"sql"}}
	for _, sparse := range []int{3, 20, 200} {
		r := rand.New(rand.NewPCG(1, uint64(sparse)))
		for iter := range 50000 {
			hl := r.IntN(64)
			if iter%50 == 0 {
				hl = 200 + r.IntN(1200)
			}
			h := foldDiffString(r, hl, sparse)
			n := foldDiffNeedle(r, h, sparse)
			if got, want := ContainsFold(h, n), referenceContainsFold(h, n); got != want {
				t.Fatalf("ContainsFold(%q, %q) = %v, want %v", h, n, got, want)
			}
			ln := strings.ToLower(n)
			if ln == "" || strings.ContainsAny(ln, " \t\n\"-:") {
				continue
			}
			q := Parse(ln, schema)
			if len(q.terms) != 1 || q.terms[0].Text != ln {
				continue
			}
			if got, want := q.Match(mapRow{"sql": h}), referenceContainsFold(h, ln); got != want {
				t.Fatalf("Match(%q, %q) = %v, want %v", h, ln, got, want)
			}
		}
	}
}

// BenchmarkQueryMatch covers Query.Match and ContainsFold over the field
// shapes the explorer, picker and job search see: short ASCII names (typical),
// 64 KiB SQL that is ASCII or carries one accent (best and common), dense
// Portuguese prose, and dense Hangul or combining marks (adversarial: every
// rune goes through the slow fold).
func BenchmarkQueryMatch(b *testing.B) {
	ascii64K := strings.Repeat("SELECT customer_id, order_amount FROM analytics.orders WHERE status = 'PAID'\n", 850)
	mixed64K := "-- São Paulo\n" + ascii64K
	densePT := strings.Repeat("valor_liquido NUMERIC Valor líquido após dedução de impostos em São Paulo (não cancelado)\n", 700)
	hangul := strings.Repeat("한글데이터베이스검색 ", 2200)
	marks := strings.Repeat("áêõ ", 6000)
	fields := []struct{ name, text string }{
		{"name", "orders_daily_2026_snapshot"},
		{"ascii64K", ascii64K},
		{"mixed64K", mixed64K},
		{"densePT", densePT},
		{"hangul", hangul},
		{"marks", marks},
	}
	queries := []struct{ name, q string }{
		{"absent", "absent_needle"},
		{"accent", "são_absent"},
		{"hit", "order_amount"},
		{"one", "q"},
	}
	for _, f := range fields {
		row := mapRow{"sql": f.text}
		for _, qc := range queries {
			q := Parse(qc.q, testSchema)
			b.Run(f.name+"/"+qc.name, func(b *testing.B) {
				b.SetBytes(int64(len(f.text)))
				b.ReportAllocs()
				for b.Loop() {
					_ = q.Match(row)
				}
			})
		}
	}
}
