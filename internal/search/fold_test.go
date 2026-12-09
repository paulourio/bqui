package search

import (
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
