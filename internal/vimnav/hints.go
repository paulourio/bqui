// Package vimnav implements a pure Go, platform-independent Vimium hint
// generator and pane navigation state machine.
package vimnav

import (
	"slices"
	"strings"
)

const (
	// MaxHintTargets caps the number of visible hint targets assigned in one pass.
	MaxHintTargets = 256
	// MaxCount caps numeric motion/command repeat prefixes.
	MaxCount = 10000
	// MaxPendingRunes caps the length of pending key sequences and hint input.
	MaxPendingRunes = 8

	// DefaultHintChars is the default home-row alphabet for Vimium hint badges.
	DefaultHintChars = "asdfghjkl"
	// DefaultLeader is the default Vim leader key in the SQL editor.
	DefaultLeader = " "
	// MinHintChars is the minimum number of unique ASCII letters in a hint alphabet.
	MinHintChars = 4
	// MaxHintChars is the maximum number of unique ASCII letters in a hint alphabet.
	MaxHintChars = 26
)

// AssignHints generates up to MaxHintTargets deterministic, shortest
// prefix-free hint codes over the unique ASCII letters in alphabet.
// If alphabet has fewer than MinHintChars unique ASCII letters, it falls back
// to DefaultHintChars. No returned hint is a prefix of any other, so
// single-letter hints match immediately on the first keypress.
func AssignHints(n int, alphabet string) []string {
	if n <= 0 {
		return nil
	}
	if n > MaxHintTargets {
		n = MaxHintTargets
	}

	chars := normalizeAlphabet(alphabet)
	k := len(chars)
	if n <= k {
		out := make([]string, n)
		for i := range n {
			out[i] = string(chars[i])
		}
		return out
	}

	// BFS leaf expansion over a k-ary trie guarantees minimum code lengths
	// and preserves the prefix-free invariant at every step.
	leaves := make([]string, k, n+n/(k-1)+k)
	for i := range k {
		leaves[i] = string(chars[i])
	}
	head := 0
	for len(leaves)-head < n {
		prefix := leaves[head]
		head++
		need := n - (len(leaves) - head)
		take := min(k, need)
		for i := range take {
			leaves = append(leaves, prefix+string(chars[i]))
		}
	}
	return slices.Clone(leaves[head:])
}

// FilterHints performs a case-insensitive prefix match of typed against labels.
// It returns the index of the exact match (or -1 if none) and the indices of
// all labels whose prefix matches typed.
func FilterHints(labels []string, typed string) (int, []int) {
	if len(labels) == 0 {
		return -1, nil
	}
	prefix := strings.ToLower(typed)
	exact := -1
	var matches []int
	for i, lbl := range labels {
		lower := strings.ToLower(lbl)
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		matches = append(matches, i)
		if prefix != "" && lower == prefix && exact == -1 {
			exact = i
		}
	}
	return exact, matches
}

func normalizeAlphabet(alphabet string) []byte {
	var seen [MaxHintChars]bool
	out := make([]byte, 0, len(alphabet))
	for i := range len(alphabet) {
		c := alphabet[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c < 'a' || c > 'z' {
			continue
		}
		idx := c - 'a'
		if seen[idx] {
			continue
		}
		seen[idx] = true
		out = append(out, c)
	}
	if len(out) < MinHintChars {
		return []byte(DefaultHintChars)
	}
	return out
}
