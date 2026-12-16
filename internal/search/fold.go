package search

import (
	"bytes"
	"slices"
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
	// Properties omits algorithmic Hangul decompositions. Unicode §3.12
	// maps a syllable to leading, vowel and optional trailing Jamo.
	// None of those Jamo have case variants or are nonspacing marks.
	if r >= 0xAC00 && r <= 0xD7A3 {
		const vowels, tails = 21, 28
		s := r - 0xAC00
		lead, vowel := 0x1100+s/(vowels*tails), 0x1161+(s/tails)%vowels
		if tail := s % tails; tail != 0 {
			return append(dst, lead, vowel, 0x11A7+tail)
		}
		return append(dst, lead, vowel)
	}
	var enc [utf8.UTFMax]byte
	n := utf8.EncodeRune(enc[:], r)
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

const (
	maxStreamNeedle = 256
	streamBufSize   = 576 // >= 2*maxStreamNeedle + 8*utf8.UTFMax
)

// ContainsFold reports whether haystack contains needle under case- and
// accent-insensitive matching.
func ContainsFold(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	if haystack == "" {
		return false
	}
	if len(needle) <= maxStreamNeedle && IndexNonASCII(needle) < 0 {
		var upperBuf [maxStreamNeedle]byte
		for i := range len(needle) {
			c := needle[i]
			if 'a' <= c && c <= 'z' {
				c -= 'a' - 'A'
			}
			upperBuf[i] = c
		}
		return containsFoldUpperASCIIBytes(haystack, upperBuf[:len(needle)])
	}
	foldedNeedle := Fold(needle)
	if foldedNeedle == "" {
		// Needle consisted only of combining marks; fall back to raw case-fold.
		return containsFoldRaw(haystack, needle)
	}
	return containsFoldPrecomputed(haystack, needle, foldedNeedle, IndexNonASCII(foldedNeedle) < 0)
}

func containsFoldPrecomputed(haystack, rawNeedle, foldedNeedle string, foldedASCII bool) bool {
	if foldedNeedle == "" {
		if rawNeedle == "" {
			return true
		}
		return containsFoldRaw(haystack, rawNeedle)
	}
	if haystack == "" {
		return false
	}
	if foldedASCII {
		return containsFoldUpperASCIIString(haystack, foldedNeedle)
	}
	return containsFoldNonASCII(haystack, foldedNeedle)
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

func containsFoldUpperASCIIString(haystack, upper string) bool {
	n := len(upper)
	if n <= maxStreamNeedle {
		var buf [maxStreamNeedle]byte
		copy(buf[:n], upper)
		return containsFoldUpperASCIIBytes(haystack, buf[:n])
	}
	if IndexNonASCII(haystack) >= 0 {
		return strings.Contains(Fold(haystack), upper)
	}
	return containsFoldPureASCII(haystack, upper)
}

func containsFoldPureASCII(haystack, upper string) bool {
	n := len(upper)
	if n > len(haystack) {
		return false
	}
	lo0, caseless0 := anchorOf(upper[0])
	if n == 1 {
		return IndexAnchor(haystack, lo0, caseless0, false) >= 0
	}
	lo1, caseless1 := anchorOf(upper[n-1])
	gap := n - 1
	for off := 0; off+n <= len(haystack); {
		rel := IndexAnchorPair(haystack[off:], lo0, caseless0, lo1, caseless1, gap, false)
		if rel < 0 {
			return false
		}
		pos := off + rel
		if asciiEqualUpperString(haystack[pos:pos+n], upper) {
			return true
		}
		off = pos + 1
	}
	return false
}

// containsFoldUpperASCIIBytes scans ASCII runs of haystack in a single SIMD
// pass (stopNonASCII=true) and streams across non-ASCII clusters on the stack
// without allocating Fold(haystack). Require 1 <= len(upper) <= maxStreamNeedle.
func containsFoldUpperASCIIBytes(haystack string, upper []byte) bool {
	n := len(upper)
	if n == 1 {
		return containsFoldOneASCII(haystack, upper[0])
	}
	lo0, caseless0 := anchorOf(upper[0])
	lo1, caseless1 := anchorOf(upper[n-1])
	gap := n - 1

	for off := 0; off < len(haystack); {
		var rel int
		if off+n <= len(haystack) {
			rel = IndexAnchorPair(haystack[off:], lo0, caseless0, lo1, caseless1, gap, true)
		} else {
			rel = IndexNonASCII(haystack[off:])
		}
		if rel < 0 {
			return false
		}
		pos := off + rel
		if haystack[pos] < utf8.RuneSelf {
			eq, nonASCII := asciiEqualOrNonASCII(haystack[pos:pos+n], upper)
			if eq {
				return true
			}
			if nonASCII < 0 {
				off = pos + 1
				continue
			}
			pos += nonASCII
		}
		// haystack[pos] >= 0x80 is the first non-ASCII byte in haystack[off:].
		start := max(off, pos-gap)
		hit, resume := streamFoldCluster(haystack, start, pos, upper, true)
		if hit {
			return true
		}
		off = resume
	}
	return false
}

// anchorOf returns the lowercase anchor byte IndexAnchor expects for the
// uppercase-ASCII needle byte c, and whether c has no letter case.
func anchorOf(c byte) (byte, bool) {
	if c < 'A' || c > 'Z' {
		return c, true
	}
	return c | 0x20, false
}

// containsFoldOneASCII reports whether haystack folds to a string holding the
// single uppercase-ASCII byte upper.
func containsFoldOneASCII(haystack string, upper byte) bool {
	lo, caseless := anchorOf(upper)
	var rbuf [8]rune
	for off := 0; off < len(haystack); {
		rel := IndexAnchor(haystack[off:], lo, caseless, true)
		if rel < 0 {
			return false
		}
		pos := off + rel
		if haystack[pos] < utf8.RuneSelf {
			return true
		}
		hit, w := matchOneNonASCIIByte(haystack[pos:], upper, rbuf[:0])
		if hit {
			return true
		}
		off = pos + w
	}
	return false
}

func matchOneNonASCIIByte(s string, wantUpper byte, rbuf []rune) (bool, int) {
	if s[0] == 0xC3 && len(s) > 1 {
		if lo := s[1]; lo >= 0x80 && lo <= 0xBF {
			if mapped := latin1Fold[lo-0x80]; mapped != 0 {
				return mapped == wantUpper, 2
			}
		}
	}
	r, w := utf8.DecodeRuneInString(s)

	return slices.Contains(AppendFoldRune(rbuf, r), rune(wantUpper)), w
}

func containsFoldNonASCII(haystack, folded string) bool {
	n := len(folded)
	if n > maxStreamNeedle {
		return strings.Contains(Fold(haystack), folded)
	}
	pos := IndexNonASCII(haystack)
	if pos < 0 {
		// Pure-ASCII haystack folds solely to ASCII bytes, so a folded needle
		// containing non-ASCII bytes cannot match.
		return false
	}
	var needleBuf [maxStreamNeedle]byte
	copy(needleBuf[:n], folded)
	start := max(0, pos-(n-1))
	hit, _ := streamFoldCluster(haystack, start, pos, needleBuf[:n], false)
	return hit
}

// streamFoldCluster folds haystack starting with known-ASCII haystack[start:pos]
// and non-ASCII haystack[pos:] into a sliding stack buffer. When returnOnASCII
// is true, it stops as soon as n-1 pure-ASCII bytes have been folded after the
// last non-ASCII rune and returns the byte offset where SIMD scanning can resume.
func streamFoldCluster(haystack string, start, pos int, needle []byte, returnOnASCII bool) (bool, int) {
	var (
		buf  [streamBufSize]byte
		rbuf [8]rune
	)
	n := len(needle)
	keepTail := n - 1
	m := 0
	for k := start; k < pos; k++ {
		buf[m] = upperASCII(haystack[k])
		m++
	}

	asciiRun := 0
	resumeAt := len(haystack)
	for i := pos; i < len(haystack); {
		if m > len(buf)-8*utf8.UTFMax {
			if m >= n && bytes.Contains(buf[:m], needle) {
				return true, 0
			}
			m = slideFoldWindow(buf[:], m, keepTail)
		}
		c := haystack[i]
		if c < utf8.RuneSelf {
			if asciiRun == 0 {
				resumeAt = i
			}
			buf[m] = upperASCII(c)
			m++
			i++
			asciiRun++
			if returnOnASCII && asciiRun == keepTail {
				return m >= n && bytes.Contains(buf[:m], needle), resumeAt
			}
			continue
		}
		asciiRun = 0
		m, i = appendFoldOneNonASCII(buf[:], m, haystack, i, rbuf[:0])
	}
	return m >= n && bytes.Contains(buf[:m], needle), len(haystack)
}

// upperASCII maps an ASCII lowercase letter to uppercase and leaves every
// other byte alone.
func upperASCII(c byte) byte {
	if 'a' <= c && c <= 'z' {
		return c - ('a' - 'A')
	}
	return c
}

// slideFoldWindow keeps the last keep bytes of buf[:m] at the front of buf and
// returns the new fill length.
func slideFoldWindow(buf []byte, m, keep int) int {
	keep = min(m, keep)
	copy(buf[:keep], buf[m-keep:m])
	return keep
}

func appendFoldOneNonASCII(buf []byte, m int, s string, i int, rbuf []rune) (int, int) {
	if s[i] == 0xC3 && i+1 < len(s) {
		if lo := s[i+1]; lo >= 0x80 && lo <= 0xBF {
			if mapped := latin1Fold[lo-0x80]; mapped != 0 {
				buf[m] = mapped
				return m + 1, i + 2
			}
		}
	}
	r, w := utf8.DecodeRuneInString(s[i:])
	for _, fr := range AppendFoldRune(rbuf, r) {
		m += utf8.EncodeRune(buf[m:], fr)
	}
	return m, i + w
}

func asciiEqualUpperString(sub, upper string) bool {
	if len(sub) != len(upper) {
		return false
	}
	for i := range len(upper) {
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

// asciiEqualOrNonASCII compares sub against uppercase-ASCII upper. If sub
// contains a byte >= 0x80 before or at a mismatch, it returns (false, idx)
// where idx is the first non-ASCII byte offset in sub; otherwise (eq, -1).
func asciiEqualOrNonASCII(sub string, upper []byte) (bool, int) {
	if len(sub) != len(upper) {
		return false, -1
	}
	eq := true
	for i := range upper {
		b := sub[i]
		if b >= utf8.RuneSelf {
			return false, i
		}
		if eq {
			if 'a' <= b && b <= 'z' {
				b -= 'a' - 'A'
			}
			if b != upper[i] {
				eq = false
			}
		}
	}
	return eq, -1
}
