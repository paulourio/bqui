// Package picker matches and ranks results for a single Telescope panel.
package picker

import (
	"cmp"
	"context"
	"errors"
	"math/bits"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
)

// Mode selects the fields and matching rule.
type Mode int

// Picker modes in segmented-control order.
const (
	All Mode = iota
	Names
	SQL
	Metadata
)

// Source is a bit mask of searchable collections.
type Source uint8

// Search sources, individually selectable in every mode.
const (
	Catalog Source = 1 << iota
	Queries
	Jobs
	Snapshots
	AllSources = Catalog | Queries | Jobs | Snapshots
)

// Request describes a single immutable search.
type Request struct {
	Prompt           string
	Mode             Mode
	Sources          Source
	Regex            bool
	TableObjectsOnly bool // restrict catalog name matches to tables, datasets and models
}

// Key identifies the target independently of its display order.
type Key struct {
	Source                         Source
	Project, Dataset, Name, FileID string
	Kind                           catalog.SearchObjectKind
	ID                             int64
}

// Field identifies which representation the match offsets address.
type Field uint8

// Match locations refer to a name, SQL body or metadata projection.
const (
	NameField Field = iota
	SQLField
	MetadataField
)

// Hit holds a result and the body-relative location of its best match.
type Hit struct {
	Key                    Key
	Title, Detail, Excerpt string
	// Place is where the hit lives: project and dataset, the job's
	// project and location, or a query's workbook. Detail repeats it.
	Place                      string
	Line, Start, End, Column   int
	Score                      int
	Field                      Field
	MetadataPath               string
	previewOffset, previewLine int
	// Locators used when opening or previewing a row.
	FileID, Path, JobType string
	RunID                 int64
	Object                catalog.SearchHit
}

// Job returns the remote identity of a job hit.
func (k Key) Job() bq.JobRef {
	return bq.JobRef{Project: k.Project, Location: k.Dataset, JobID: k.Name}
}

type matcher struct {
	Request
	pattern        *regexp.Regexp
	needle         []rune
	literal        []rune
	failure        []int
	asciiUpper     string
	anchorIdx      int
	anchorLo       byte
	anchorCaseless bool
	anchorUnicode  bool
	hasUnicodeFold bool
}

func compile(r Request) (matcher, error) {
	m := matcher{Request: r}
	if len(r.Prompt) > 1024 {
		return m, errors.New("Search text exceeds 1,024 bytes")
	}
	if r.Prompt == "" {
		return m, nil
	}
	m.needle = []rune(r.Prompt)
	for i, c := range m.needle {
		m.needle[i] = foldLiteral(c)
	}
	if r.Mode == Names {
		return m, nil
	}
	if r.Regex && (r.Mode == SQL || r.Mode == Metadata) {
		var err error
		m.pattern, err = regexp.Compile("(?i:" + r.Prompt + ")")
		return m, err
	}
	m.literal = m.needle
	m.failure = make([]int, len(m.literal))
	for i, j := 1, 0; i < len(m.literal); i++ {
		for j > 0 && m.literal[i] != m.literal[j] {
			j = m.failure[j-1]
		}
		if m.literal[i] == m.literal[j] {
			j++
		}
		m.failure[i] = j
	}
	initASCII(&m)
	return m, nil
}

func initASCII(m *matcher) {
	if len(m.literal) == 0 {
		return
	}
	buf := make([]byte, len(m.literal))
	caseless, pureLetter := -1, -1
	for i, c := range m.literal {
		if c < 0 || c >= utf8.RuneSelf || c == '\n' || c == '\r' {
			return
		}
		b := byte(c & 0x7f)
		buf[i] = b
		if b < 'A' || b > 'Z' {
			if caseless < 0 {
				caseless = i
			}
			continue
		}
		if b == 'K' || b == 'S' {
			m.hasUnicodeFold = true
		} else if pureLetter < 0 {
			pureLetter = i
		}
	}
	m.asciiUpper = string(buf)
	switch {
	case caseless >= 0:
		m.anchorIdx, m.anchorLo, m.anchorCaseless = caseless, buf[caseless], true
	case pureLetter >= 0:
		m.anchorIdx, m.anchorLo = pureLetter, buf[pureLetter]|0x20
	default:
		m.anchorIdx, m.anchorLo, m.anchorUnicode = 0, buf[0]|0x20, true
	}
}

// Use the same simple case-fold equivalence classes as Go's regexp engine.
func foldLiteral(r rune) rune {
	if r < utf8.RuneSelf {
		if 'a' <= r && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	return foldLiteralUnicode(r)
}

func foldLiteralUnicode(r rune) rune {
	smallest := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		smallest = min(smallest, next)
	}
	return smallest
}

const matchChunk = 64 << 10

// lineMatch returns the first byte range. Literal searches use the
// compiled prefix table and retain no scratch space proportional to a line.
func (m *matcher) lineMatch(ctx context.Context, line string) (int, int) {
	if m.pattern != nil {
		if loc := m.pattern.FindStringIndex(line); loc != nil {
			return loc[0], loc[1]
		}
		return -1, -1
	}
	return m.literalMatch(ctx, line)
}

func (m *matcher) literalMatch(ctx context.Context, line string) (int, int) {
	if m.asciiUpper != "" {
		return m.asciiLineMatch(ctx, line)
	}
	return m.literalMatchRunes(ctx, line)
}

func (m *matcher) asciiLineMatch(ctx context.Context, line string) (int, int) {
	n := len(m.asciiUpper)
	nextCheck := matchChunk
	for searchFrom := 0; searchFrom < len(line); {
		if searchFrom >= nextCheck {
			if ctx.Err() != nil {
				return -1, -1
			}
			nextCheck = searchFrom + matchChunk
		}
		winEnd := min(len(line), nextCheck)
		rel := nextAnchor(line[searchFrom:winEnd], m.anchorLo, m.anchorCaseless, m.anchorUnicode)
		if rel < 0 {
			searchFrom = winEnd
			continue
		}
		pos := searchFrom + rel
		if m.hasUnicodeFold && hasHighByteNear(line, pos, n) {
			return m.literalMatchRunes(ctx, line)
		}
		cand := pos - m.anchorIdx
		if cand >= 0 && cand+n <= len(line) && asciiEqualUpper(line[cand:cand+n], m.asciiUpper) {
			return cand, cand + n
		}
		searchFrom = pos + 1
	}
	return -1, -1
}

func nextAnchor(s string, anchorLo byte, caseless, unicodeFold bool) int {
	if caseless {
		return strings.IndexByte(s, anchorLo)
	}
	const (
		loOnes = 0x0101010101010101
		hiBits = 0x8080808080808080
		case32 = 0x2020202020202020
	)
	mask := uint64(anchorLo) * loOnes
	offset := 0
	rem := s
	for len(rem) >= 8 {
		w := uint64(rem[0]) | uint64(rem[1])<<8 | uint64(rem[2])<<16 | uint64(rem[3])<<24 |
			uint64(rem[4])<<32 | uint64(rem[5])<<40 | uint64(rem[6])<<48 | uint64(rem[7])<<56
		diff := (w | case32) ^ mask
		hits := ((diff - loOnes) &^ diff) & hiBits
		if unicodeFold {
			hits |= w & hiBits
		}
		if hits != 0 {
			return offset + (bits.TrailingZeros64(hits) >> 3)
		}
		offset += 8
		rem = rem[8:]
	}
	for i := range len(rem) {
		b := rem[i]
		if (b|0x20) == anchorLo || (unicodeFold && b >= utf8.RuneSelf) {
			return offset + i
		}
	}
	return -1
}

func asciiEqualUpper(sub, upper string) bool {
	if len(sub) != len(upper) {
		return false
	}
	for i := range len(upper) {
		b := sub[i]
		if b >= utf8.RuneSelf {
			return false
		}
		if 'a' <= b && b <= 'z' {
			b -= 'a' - 'A'
		}
		if b != upper[i] {
			return false
		}
	}
	return true
}

func hasHighByteNear(s string, pos, n int) bool {
	lo := max(0, pos-3*n)
	hi := min(len(s), pos+3*n+3)
	sub := s[lo:hi]
	for i := range len(sub) {
		if sub[i] >= utf8.RuneSelf {
			return true
		}
	}
	return false
}

func (m *matcher) literalMatchRunes(ctx context.Context, line string) (int, int) {
	lit := m.literal
	fail := m.failure
	n := len(lit)
	if n == 0 || len(fail) < n {
		return -1, -1
	}
	fail = fail[:n]
	j, nextCheck := 0, matchChunk
	for pos, r := range line {
		if pos >= nextCheck {
			if ctx.Err() != nil {
				return -1, -1
			}
			nextCheck = pos + matchChunk
		}
		rFold := foldLiteral(r)
		for j > 0 && j < n && lit[j] != rFold {
			j = fail[j-1]
		}
		if j < n && lit[j] != rFold {
			continue
		}
		j++
		if j == n {
			return literalSpanEnd(line, pos, n)
		}
	}
	return -1, -1
}

func literalSpanEnd(line string, pos, count int) (int, int) {
	if uint(pos) >= uint(len(line)) {
		return -1, -1
	}
	_, width := utf8.DecodeRuneInString(line[pos:])
	start, end := pos, pos+width
	for left := count - 1; left > 0 && start > 0; left-- {
		_, width = utf8.DecodeLastRuneInString(line[:start])
		start -= width
	}
	return start, end
}

func isWordBoundary(prev, cur rune, sep bool) bool {
	return sep || isCamelBoundary(prev, cur)
}

func isCamelBoundary(prev, cur rune) bool {
	if prev <= 0 || cur < 0 {
		return false
	}
	if prev < utf8.RuneSelf && cur < utf8.RuneSelf {
		return prev >= 'a' && prev <= 'z' && cur >= 'A' && cur <= 'Z'
	}
	return unicode.IsLower(prev) && unicode.IsUpper(cur)
}

// nameScore prefers exact, prefix, adjacent, then separated letters. A miss
// on an identifier stays a miss when more letters are appended to the prompt.
func (m *matcher) nameScore(name string) int {
	if len(m.needle) == 0 {
		return 1
	}
	if strings.EqualFold(name, m.Prompt) {
		return 10000
	}
	i, score, previous := 0, 0, -2
	prefix, boundary := true, true
	var prevRune rune
	for pos, c := range name {
		if foldLiteral(c) != m.needle[i] {
			prefix = false
			boundary = c == '_' || c == '.' || c == '/' || c == '-' || c == ' '
			prevRune = c
			continue
		}
		score += 3
		if isWordBoundary(prevRune, c, boundary) {
			score += 15
		}
		if previous == pos {
			score += 8
		}
		previous = pos + utf8.RuneLen(c)
		i++
		if i == len(m.needle) {
			if prefix {
				return 8000
			}
			return 3000 + min(score, 2000)
		}
		boundary = c == '_' || c == '.' || c == '/' || c == '-' || c == ' '
		prevRune = c
	}
	return 0
}

type lineSpan struct {
	line                        string
	lineNum, offset, start, end int
}

func (m *matcher) contentMatch(ctx context.Context, body string, h Hit) (Hit, bool) {
	return m.matchLines(ctx, body, h)
}

func (m *matcher) matchLines(ctx context.Context, body string, h Hit) (Hit, bool) {
	span, ok := m.locateLines(ctx, body)
	if !ok {
		return h, false
	}
	return fillMatchedLine(body, h, span), true
}

func (m *matcher) locateLines(ctx context.Context, body string) (lineSpan, bool) {
	if m.pattern == nil && len(m.literal) == 0 {
		return lineSpan{}, false
	}
	if m.asciiUpper != "" {
		return m.locateLinesASCII(ctx, body)
	}
	return m.locateLinesSlow(ctx, body)
}

func (m *matcher) locateLinesSlow(ctx context.Context, body string) (lineSpan, bool) {
	n, offset, nextCheck := 0, 0, 0
	for {
		if offset >= nextCheck {
			if ctx.Err() != nil {
				return lineSpan{}, false
			}
			nextCheck = offset + matchChunk
		}
		n++
		raw, _, hasNL := strings.Cut(body[offset:], "\n")
		last := !hasNL
		line := raw
		if hasNL {
			line = strings.TrimSuffix(line, "\r")
		}
		start, end := m.lineMatch(ctx, line)
		if start < 0 {
			if last {
				return lineSpan{}, false
			}
			offset += len(raw) + 1
			continue
		}
		return lineSpan{line: line, lineNum: n, offset: offset, start: start, end: end}, true
	}
}

func (m *matcher) locateLinesASCII(ctx context.Context, body string) (lineSpan, bool) {
	n := len(m.asciiUpper)
	nextCheck := 0
	for searchFrom := 0; searchFrom < len(body); {
		if searchFrom >= nextCheck {
			if ctx.Err() != nil {
				return lineSpan{}, false
			}
			nextCheck = searchFrom + matchChunk
		}
		winEnd := min(len(body), nextCheck)
		rel := nextAnchor(body[searchFrom:winEnd], m.anchorLo, m.anchorCaseless, m.anchorUnicode)
		if rel < 0 {
			searchFrom = winEnd
			continue
		}
		pos := searchFrom + rel
		needLine := m.hasUnicodeFold && hasHighByteNear(body, pos, n)
		cand := pos - m.anchorIdx
		if !needLine && (cand < 0 || cand+n > len(body) || !asciiEqualUpper(body[cand:cand+n], m.asciiUpper)) {
			searchFrom = pos + 1
			continue
		}
		line, lineStart, rawEnd := sliceEnclosingLine(body, pos)
		if start, end := m.lineMatch(ctx, line); start >= 0 {
			lineNum := 1 + strings.Count(body[:lineStart], "\n")
			return lineSpan{line: line, lineNum: lineNum, offset: lineStart, start: start, end: end}, true
		}
		searchFrom = rawEnd + 1
	}
	return lineSpan{}, false
}

func sliceEnclosingLine(body string, pos int) (line string, lineStart, rawEnd int) {
	lineStart = strings.LastIndexByte(body[:pos], '\n') + 1
	tail, _, hasNL := strings.Cut(body[pos:], "\n")
	rawEnd = pos + len(tail)
	line = body[lineStart:rawEnd]
	if hasNL {
		line = strings.TrimSuffix(line, "\r")
	}
	return line, lineStart, rawEnd
}

func fillMatchedLine(body string, h Hit, span lineSpan) Hit {
	return matchedLine(body, span.line, h, span.lineNum, span.offset, span.start, span.end)
}

func matchedLine(body, line string, h Hit, n, offset, start, end int) Hit {
	left := max(0, start-96)
	for left > 0 && left < len(line) && !utf8.RuneStart(line[left]) {
		left--
	}
	right := min(len(line), left+384)
	for right < len(line) && !utf8.RuneStart(line[right]) {
		right++
	}
	pos := offset + start
	anchor := max(0, pos-1024)
	for anchor > 0 && anchor < len(body) && !utf8.RuneStart(body[anchor]) {
		anchor--
	}
	h.previewOffset, h.previewLine = anchor, n-strings.Count(body[anchor:pos], "\n")
	h.Excerpt = strings.Clone(line[left:right])
	if h.Key.Source == Catalog && h.Field == MetadataField {
		path, _, _ := strings.Cut(line, "  ")
		h.MetadataPath = strings.Clone(path[:min(len(path), 384)])
	}
	h.Line, h.Start, h.End = n, start, end
	h.Column = 1
	for _, r := range line[:start] {
		h.Column++
		if r > 0xffff {
			h.Column++
		}
	}
	h.Score = 2000
	return h
}

const resultLimit = 100

type ranked struct {
	hits  []Hit
	index map[Key]int
}

func newRanked() ranked {
	return ranked{
		hits:  make([]Hit, 0, resultLimit),
		index: make(map[Key]int, resultLimit),
	}
}

func better(a, b *Hit) int {
	if d := cmp.Compare(b.Score, a.Score); d != 0 {
		return d
	}
	if d := cmp.Compare(a.Title, b.Title); d != 0 {
		return d
	}
	x, y := &a.Key, &b.Key
	if d := cmp.Compare(x.Source, y.Source); d != 0 {
		return d
	}
	if d := cmp.Compare(x.Project, y.Project); d != 0 {
		return d
	}
	if d := cmp.Compare(x.Dataset, y.Dataset); d != 0 {
		return d
	}
	if d := cmp.Compare(x.Name, y.Name); d != 0 {
		return d
	}
	if d := cmp.Compare(x.FileID, y.FileID); d != 0 {
		return d
	}
	if d := cmp.Compare(x.Kind, y.Kind); d != 0 {
		return d
	}
	return cmp.Compare(y.ID, x.ID)
}

func (r *ranked) siftUp(j int) {
	hits := r.hits
	if uint(j) >= uint(len(hits)) {
		return
	}
	start := j
	moving := hits[j]
	for j > 0 {
		parent := int(uint(j-1) >> 1)
		if better(&moving, &hits[parent]) <= 0 {
			break
		}
		hits[j] = hits[parent]
		r.index[hits[j].Key] = j
		j = parent
	}
	if j != start {
		hits[j] = moving
		r.index[moving.Key] = j
	}
}

func (r *ranked) siftDown(i0 int) bool {
	hits := r.hits
	n := len(hits)
	if uint(i0) >= uint(n) {
		return false
	}
	i := i0
	moving := hits[i]
	for {
		left := 2*i + 1
		if left >= n || left < 0 {
			break
		}
		child := left
		if right := left + 1; right < n && better(&hits[right], &hits[left]) > 0 {
			child = right
		}
		if better(&hits[child], &moving) <= 0 {
			break
		}
		hits[i] = hits[child]
		r.index[hits[i].Key] = i
		i = child
	}
	if i == i0 {
		return false
	}
	hits[i] = moving
	r.index[moving.Key] = i
	return true
}

func (r *ranked) fix(i int) {
	if !r.siftDown(i) {
		r.siftUp(i)
	}
}

func (r *ranked) offer(h Hit) { r.offerLimit(&h, resultLimit) }

func (r *ranked) offerLimit(h *Hit, limit int) {
	if i, ok := r.index[h.Key]; ok && uint(i) < uint(len(r.hits)) {
		old := &r.hits[i]
		oldRunID := old.RunID
		if h.RunID != 0 && oldRunID == 0 {
			old.RunID = h.RunID
		}
		d := better(h, old)
		if d < 0 || (d == 0 && h.Key.Source == Jobs && h.RunID == 0 && oldRunID != 0) {
			runID := h.RunID
			if runID == 0 {
				runID = oldRunID
			}
			*old = *h
			old.RunID = runID
			if d < 0 {
				r.fix(i)
			}
		}
		return
	}
	if limit <= 0 {
		return
	}
	if len(r.hits) >= limit {
		if better(h, &r.hits[0]) >= 0 {
			return
		}
		delete(r.index, r.hits[0].Key)
		r.hits[0] = *h
		r.index[h.Key] = 0
		r.siftDown(0)
		return
	}
	pos := len(r.hits)
	r.index[h.Key] = pos
	r.hits = append(r.hits, *h)
	r.siftUp(pos)
}

func (r *ranked) sorted() []Hit {
	n := len(r.hits)
	if n <= 1 {
		return slices.Clone(r.hits)
	}
	var scratch [resultLimit + 64]int
	var order []int
	if n <= len(scratch) {
		order = scratch[:n]
	} else {
		order = make([]int, n)
	}
	for i := range order {
		order[i] = i
	}
	hits := r.hits
	slices.SortFunc(order, func(i, j int) int {
		return better(&hits[i], &hits[j])
	})
	out := make([]Hit, n)
	for k, idx := range order {
		out[k] = hits[idx]
	}
	return out
}
