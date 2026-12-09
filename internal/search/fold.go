package search

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// latin1Fold maps UTF-8 Latin-1 Supplement code points U+00C0..U+00FF
// (encoded as 0xC3 0x80..0xBF) that fold to a single ASCII uppercase letter
// under NFD + strip Mn + SimpleFold. Zero means fall back to the general path
// (e.g. Æ, Ð, ×, Ø, Þ, ß, ÷).
var latin1Fold = [64]byte{
	// 0xC0..0xCF: À Á Â Ã Ä Å Æ Ç È É Ê Ë Ì Í Î Ï
	'A', 'A', 'A', 'A', 'A', 'A', 0, 'C', 'E', 'E', 'E', 'E', 'I', 'I', 'I', 'I',
	// 0xD0..0xDF: Ð Ñ Ò Ó Ô Õ Ö × Ø Ù Ú Û Ü Ý Þ ß
	0, 'N', 'O', 'O', 'O', 'O', 'O', 0, 0, 'U', 'U', 'U', 'U', 'Y', 0, 0,
	// 0xE0..0xEF: à á â ã ä å æ ç è é ê ë ì í î ï
	'A', 'A', 'A', 'A', 'A', 'A', 0, 'C', 'E', 'E', 'E', 'E', 'I', 'I', 'I', 'I',
	// 0xF0..0xFF: ð ñ ò ó ô õ ö ÷ ø ù ú û ü ý þ ÿ
	0, 'N', 'O', 'O', 'O', 'O', 'O', 0, 0, 'U', 'U', 'U', 'U', 'Y', 0, 'Y',
}

// FoldRune returns the canonical case-folded representative of r, using the
// same simple case-fold equivalence classes as Go's regexp engine (smallest
// rune in unicode.SimpleFold's cycle, so ASCII folds to uppercase).
func FoldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'a' <= r && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	return foldRuneUnicode(r)
}

func foldRuneUnicode(r rune) rune {
	smallest := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		smallest = min(smallest, next)
	}
	return smallest
}

// AppendFoldRune appends the accent-stripped, case-folded rune(s) for r to dst.
// Nonspacing combining marks (unicode.Mn) are dropped (appending zero runes).
// Most characters append one rune; Hangul syllables decompose into 2–3 Jamo.
func AppendFoldRune(dst []rune, r rune) []rune {
	if r < utf8.RuneSelf {
		if 'a' <= r && r <= 'z' {
			r -= 'a' - 'A'
		}
		return append(dst, r)
	}
	if r >= 0x00C0 && r <= 0x00FF {
		if b := latin1Fold[r-0x00C0]; b != 0 {
			return append(dst, rune(b))
		}
		return append(dst, foldRuneUnicode(r))
	}
	if unicode.Is(unicode.Mn, r) {
		return dst
	}
	return appendFoldRuneSlow(dst, r)
}

func appendFoldRuneSlow(dst []rune, r rune) []rune {
	var enc [utf8.UTFMax]byte
	n := utf8.EncodeRune(enc[:], r)
	// norm.Properties.Decomposition does not decompose Hangul syllables
	// (U+AC00..U+D7A3), so delegate those to norm.NFD.Append.
	if r >= 0xAC00 && r <= 0xD7A3 {
		var buf [32]byte
		dec := norm.NFD.Append(buf[:0], enc[:n]...)
		return appendFoldUTF8(dst, dec)
	}
	if dec := norm.NFD.Properties(enc[:n]).Decomposition(); dec != nil {
		return appendFoldUTF8(dst, dec)
	}
	return append(dst, foldRuneUnicode(r))
}

func appendFoldUTF8(dst []rune, b []byte) []rune {
	for len(b) > 0 {
		dr, w := utf8.DecodeRune(b)
		b = b[w:]
		if dr < utf8.RuneSelf {
			if 'a' <= dr && dr <= 'z' {
				dr -= 'a' - 'A'
			}
			dst = append(dst, dr)
			continue
		}
		if unicode.Is(unicode.Mn, dr) {
			continue
		}
		dst = append(dst, foldRuneUnicode(dr))
	}
	return dst
}

// Fold returns the accent-stripped, case-folded form of s (ASCII letters in
// uppercase, nonspacing marks removed after NFD decomposition).
// Pure-ASCII inputs that are already uppercase are returned without allocation.
func Fold(s string) string {
	if s == "" {
		return ""
	}
	firstNonASCII := IndexNonASCII(s)
	if firstNonASCII < 0 {
		return foldASCIIUpper(s)
	}
	var b strings.Builder
	b.Grow(len(s))
	writeFoldASCIIUpper(&b, s[:firstNonASCII])
	writeFoldRemainder(&b, s[firstNonASCII:])
	return b.String()
}

func writeFoldRemainder(b *strings.Builder, s string) {
	var rbuf [8]rune
	for i := 0; i < len(s); {
		if s[i] < utf8.RuneSelf {
			next := IndexNonASCII(s[i:])
			if next < 0 {
				writeFoldASCIIUpper(b, s[i:])
				return
			}
			writeFoldASCIIUpper(b, s[i:i+next])
			i += next
			continue
		}
		i += writeFoldOneNonASCII(b, s[i:], rbuf[:0])
	}
}

func writeFoldOneNonASCII(b *strings.Builder, s string, rbuf []rune) int {
	// Fast path for UTF-8 Latin-1 Supplement (0xC3 0x80..0xBF): covers
	// Portuguese, Spanish, French, German, Italian accents in one table lookup.
	if s[0] == 0xC3 && len(s) > 1 {
		if lo := s[1]; lo >= 0x80 && lo <= 0xBF {
			if mapped := latin1Fold[lo-0x80]; mapped != 0 {
				b.WriteByte(mapped)
				return 2
			}
		}
	}
	r, w := utf8.DecodeRuneInString(s)
	for _, fr := range AppendFoldRune(rbuf, r) {
		b.WriteRune(fr)
	}
	return w
}

// FoldRunes returns the accent-stripped, case-folded runes of s.
// If s is non-empty and consists solely of combining marks (so stripping Mn
// yields an empty slice), FoldRunes falls back to case-folding without
// stripping marks so a bare diacritic prompt does not match every string.
func FoldRunes(s string) []rune {
	if s == "" {
		return nil
	}
	out := make([]rune, 0, len(s))
	for _, r := range s {
		out = AppendFoldRune(out, r)
	}
	if len(out) == 0 {
		for _, r := range s {
			out = append(out, FoldRune(r))
		}
	}
	return out
}

func foldASCIIUpper(s string) string {
	for i := range len(s) {
		if b := s[i]; 'a' <= b && b <= 'z' {
			var buf strings.Builder
			buf.Grow(len(s))
			buf.WriteString(s[:i])
			writeFoldASCIIUpper(&buf, s[i:])
			return buf.String()
		}
	}
	return s
}

func writeFoldASCIIUpper(b *strings.Builder, s string) {
	start := 0
	for i := range len(s) {
		if c := s[i]; 'a' <= c && c <= 'z' {
			if start < i {
				b.WriteString(s[start:i])
			}
			b.WriteByte(c - ('a' - 'A'))
			start = i + 1
		}
	}
	if start < len(s) {
		b.WriteString(s[start:])
	}
}

// ContainsFold reports whether haystack contains needle under case- and
// accent-insensitive matching.
func ContainsFold(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	if haystack == "" {
		return false
	}
	if IndexNonASCII(needle) < 0 && IndexNonASCII(haystack) < 0 {
		return containsFoldASCII(haystack, needle)
	}
	foldedNeedle := Fold(needle)
	if foldedNeedle == "" {
		// Needle consisted only of combining marks; fall back to raw case-fold.
		return containsFoldRaw(haystack, needle)
	}
	return strings.Contains(Fold(haystack), foldedNeedle)
}

func containsFoldRaw(haystack, needle string) bool {
	nf := make([]rune, 0, len(needle))
	for _, r := range needle {
		nf = append(nf, FoldRune(r))
	}
	hf := make([]rune, 0, len(haystack))
	for _, r := range haystack {
		hf = append(hf, FoldRune(r))
	}
	return strings.Contains(string(hf), string(nf))
}

func containsFoldASCII(haystack, needle string) bool {
	n := len(needle)
	if n > len(haystack) {
		return false
	}
	var upperBuf [64]byte
	var upper []byte
	if n <= len(upperBuf) {
		upper = upperBuf[:n]
	} else {
		upper = make([]byte, n)
	}
	for i := range n {
		c := needle[i]
		if 'a' <= c && c <= 'z' {
			c -= 'a' - 'A'
		}
		upper[i] = c
	}
	first := upper[0]
	caseless0 := first < 'A' || first > 'Z'
	lo0 := first
	if !caseless0 {
		lo0 |= 0x20
	}
	if n == 1 {
		return IndexAnchor(haystack, lo0, caseless0, false) >= 0
	}
	last := upper[n-1]
	caseless1 := last < 'A' || last > 'Z'
	lo1 := last
	if !caseless1 {
		lo1 |= 0x20
	}
	gap := n - 1
	for off := 0; off+n <= len(haystack); {
		rel := IndexAnchorPair(haystack[off:], lo0, caseless0, lo1, caseless1, gap, false)
		if rel < 0 {
			return false
		}
		pos := off + rel
		if asciiEqualUpperBytes(haystack[pos:pos+n], upper) {
			return true
		}
		off = pos + 1
	}
	return false
}

func asciiEqualUpperBytes(sub string, upper []byte) bool {
	if len(sub) != len(upper) {
		return false
	}
	for i := range upper {
		b := sub[i]
		if 'a' <= b && b <= 'z' {
			b -= 'a' - 'A'
		}
		if b != upper[i] {
			return false
		}
	}
	return true
}
