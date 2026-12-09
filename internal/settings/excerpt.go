package settings

import (
	"strings"
	"unicode"
)

// Excerpt shortens text for a row's first view and reports whether anything
// was left out, so the window can offer the rest. Text within limit runes
// comes back unchanged. A longer text is cut, in order of preference:
//
//  1. after a sentence that ends in the last two thirds of the limit, with
//     no ellipsis, since the sentence reads whole;
//  2. at a word break in the last third, with an ellipsis;
//  3. at the limit, with an ellipsis, when the text has no such break.
func Excerpt(text string, limit int) (string, bool) {
	runes := []rune(text)
	if limit <= 0 || len(runes) <= limit {
		return text, false
	}

	for i := limit; i >= limit/3 && i > 0; i-- {
		if unicode.IsSpace(runes[i]) && isSentenceEnd(runes[i-1]) {
			return string(runes[:i]), true
		}
	}

	for i := limit; i > limit*2/3; i-- {
		if unicode.IsSpace(runes[i]) {
			return strings.TrimRightFunc(string(runes[:i]), unicode.IsSpace) + "…", true
		}
	}

	return string(runes[:limit]) + "…", true
}

func isSentenceEnd(r rune) bool {
	return r == '.' || r == '!' || r == '?'
}
