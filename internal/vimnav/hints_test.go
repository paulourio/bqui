package vimnav

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func TestAssignHintsPrefixFreeAndOptimal(t *testing.T) {
	t.Parallel()

	alphabets := []struct {
		name      string
		input     string
		wantChars string
	}{
		{name: "qwerty_home", input: "asdfghjkl", wantChars: "asdfghjkl"},
		{name: "dvorak_home", input: "aoeuidhtns", wantChars: "aoeuidhtns"},
		{name: "min_four", input: "asdf", wantChars: "asdf"},
		{name: "full_alpha", input: "abcdefghijklmnopqrstuvwxyz", wantChars: "abcdefghijklmnopqrstuvwxyz"},
		{name: "mixed_dedup", input: "A1S!d@F#a$s", wantChars: "asdf"},
	}

	for _, tc := range alphabets {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			allowed := make(map[byte]bool, len(tc.wantChars))
			for i := range len(tc.wantChars) {
				allowed[tc.wantChars[i]] = true
			}
			k := len(tc.wantChars)

			for n := 1; n <= 300; n++ {
				hints := AssignHints(n, tc.input)
				wantLen := min(n, MaxHintTargets)
				if len(hints) != wantLen {
					t.Fatalf("n=%d: got %d hints, want %d", n, len(hints), wantLen)
				}

				// Determinism check.
				if again := AssignHints(n, tc.input); !slices.Equal(hints, again) {
					t.Fatalf("n=%d: AssignHints is non-deterministic", n)
				}

				seen := make(map[string]int, len(hints))
				minLen, maxLen := math.MaxInt, 0
				kraft := 0.0
				for i, h := range hints {
					if h == "" {
						t.Fatalf("n=%d: hint[%d] is empty", n, i)
					}
					if prev, dup := seen[h]; dup {
						t.Fatalf("n=%d: duplicate hint %q at %d and %d", n, h, prev, i)
					}
					seen[h] = i
					for j := range len(h) {
						if !allowed[h[j]] {
							t.Fatalf("n=%d: hint %q contains disallowed byte %q", n, h, h[j])
						}
					}
					minLen = min(minLen, len(h))
					maxLen = max(maxLen, len(h))
					kraft += math.Pow(float64(k), -float64(len(h)))
				}

				if kraft > 1.0+1e-9 {
					t.Fatalf("n=%d: Kraft sum %.6f exceeds 1", n, kraft)
				}
				if maxLen-minLen > 1 {
					t.Fatalf("n=%d: non-optimal lengths min=%d max=%d", n, minLen, maxLen)
				}
				if wantLen <= k && maxLen != 1 {
					t.Fatalf("n=%d <= k=%d: expected all 1-char hints, got maxLen=%d", n, k, maxLen)
				}

				// Strict prefix-free check via sorted neighbors: in a sorted slice
				// of strings, if any string is a prefix of another, it is a prefix
				// of its immediate successor.
				sorted := slices.Clone(hints)
				slices.Sort(sorted)
				for i := range len(sorted) - 1 {
					if strings.HasPrefix(sorted[i+1], sorted[i]) {
						t.Fatalf("n=%d: hint %q is a prefix of %q", n, sorted[i], sorted[i+1])
					}
				}

				// Single-char and multi-char immediate firing check via FilterHints.
				if n <= 32 || n == MaxHintTargets || n == 300 {
					for i, h := range hints {
						exact, matches := FilterHints(hints, h)
						if exact != i || !slices.Equal(matches, []int{i}) {
							t.Fatalf("n=%d hint %q: FilterHints = (%d, %v), want (%d, [%d])",
								n, h, exact, matches, i, i)
						}
						for pLen := 1; pLen < len(h); pLen++ {
							pExact, pMatches := FilterHints(hints, h[:pLen])
							if pExact != -1 {
								t.Fatalf("n=%d prefix %q of %q matched exact %d", n, h[:pLen], h, pExact)
							}
							if !slices.Contains(pMatches, i) {
								t.Fatalf("n=%d prefix %q of %q missing target %d in %v", n, h[:pLen], h, i, pMatches)
							}
						}
					}
				}
			}
		})
	}
}

func TestAssignHintsExample12(t *testing.T) {
	t.Parallel()

	got := AssignHints(12, "asdfghjkl")
	want := []string{"s", "d", "f", "g", "h", "j", "k", "l", "aa", "as", "ad", "af"}
	if !slices.Equal(got, want) {
		t.Fatalf("AssignHints(12, asdfghjkl) = %v, want %v", got, want)
	}
}

func TestAssignHintsZeroNegativeAndFallback(t *testing.T) {
	t.Parallel()

	for _, n := range []int{-100, -1, 0} {
		if got := AssignHints(n, "asdfghjkl"); got != nil {
			t.Errorf("AssignHints(%d) = %v, want nil", n, got)
		}
	}

	wantDefault := AssignHints(12, DefaultHintChars)
	invalidAlphabets := []string{
		"",
		"a",
		"ab",
		"abc",
		"aaabbbccc",
		"1234567890",
		"a1b2c3",
		"αβγδεζηθ",
	}
	for _, alpha := range invalidAlphabets {
		got := AssignHints(12, alpha)
		if !slices.Equal(got, wantDefault) {
			t.Errorf("AssignHints(12, %q) = %v, want fallback %v", alpha, got, wantDefault)
		}
	}
}

func TestFilterHints(t *testing.T) {
	t.Parallel()

	labels := AssignHints(12, "asdfghjkl")
	tests := []struct {
		name        string
		labels      []string
		typed       string
		wantExact   int
		wantMatches []int
	}{
		{
			name:        "empty_labels",
			labels:      nil,
			typed:       "a",
			wantExact:   -1,
			wantMatches: nil,
		},
		{
			name:        "empty_typed_matches_all",
			labels:      []string{"s", "aa", "as"},
			typed:       "",
			wantExact:   -1,
			wantMatches: []int{0, 1, 2},
		},
		{
			name:        "single_char_exact",
			labels:      labels,
			typed:       "s",
			wantExact:   0,
			wantMatches: []int{0},
		},
		{
			name:        "case_insensitive_exact",
			labels:      labels,
			typed:       "AF",
			wantExact:   11,
			wantMatches: []int{11},
		},
		{
			name:        "prefix_narrows_without_exact",
			labels:      labels,
			typed:       "A",
			wantExact:   -1,
			wantMatches: []int{8, 9, 10, 11},
		},
		{
			name:        "no_match",
			labels:      labels,
			typed:       "z",
			wantExact:   -1,
			wantMatches: nil,
		},
		{
			name:        "non_prefix_free_input",
			labels:      []string{"a", "ab", "ac"},
			typed:       "a",
			wantExact:   0,
			wantMatches: []int{0, 1, 2},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			exact, matches := FilterHints(tc.labels, tc.typed)
			if exact != tc.wantExact || !slices.Equal(matches, tc.wantMatches) {
				t.Fatalf("FilterHints(%v, %q) = (%d, %v), want (%d, %v)",
					tc.labels, tc.typed, exact, matches, tc.wantExact, tc.wantMatches)
			}
		})
	}
}
