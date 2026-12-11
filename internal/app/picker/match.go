// Package picker matches and ranks results for a single Telescope panel.
package picker

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/search"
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
	g          grammar // the terms Telescope applies itself (grammar.go)
	pattern    *regexp.Regexp
	needle     []rune
	literal    []rune
	failure    []int
	foldedUTF8 string
	asciiUpper string
	stripMarks bool
	lo0        byte
	caseless0  bool
	lo1        byte
	caseless1  bool
	hasNewline bool
}

func compile(r Request) (matcher, error) {
	m := matcher{Request: r}
	if len(r.Prompt) > maxPromptBytes {
		return m, errors.New("Search text exceeds 1,024 bytes")
	}
	if r.Prompt == "" {
		return m, nil
	}
	m.hasNewline = strings.ContainsAny(r.Prompt, "\n\r")
	folded := search.Fold(r.Prompt)
	if folded != "" {
		m.stripMarks = true
		m.foldedUTF8 = folded
		m.needle = []rune(folded)
	} else {
		// Prompt consists solely of combining marks; fall back to raw case-fold.
		m.needle = search.FoldRunes(r.Prompt)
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
	if len(m.literal) == 0 || !m.stripMarks || m.hasNewline {
		return
	}
	buf := make([]byte, len(m.literal))
	for i, c := range m.literal {
		if c < 0 || c >= utf8.RuneSelf || c == '\n' || c == '\r' {
			return
		}
		buf[i] = byte(c & 0x7f)
	}
	m.asciiUpper = string(buf)
	m.lo0, m.caseless0 = anchorByte(buf[0])
	if len(buf) >= 2 {
		m.lo1, m.caseless1 = anchorByte(buf[len(buf)-1])
	}
}

func anchorByte(upper byte) (lo byte, caseless bool) {
	if upper >= 'A' && upper <= 'Z' {
		return upper | 0x20, false
	}
	return upper, true
}

const matchChunk = 64 << 10

// maxPromptBytes caps a search's text.
const maxPromptBytes = 1024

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

func (m *matcher) findAnchor(s string, stopNonASCII bool) int {
	if len(m.asciiUpper) >= 2 {
		return search.IndexAnchorPair(s, m.lo0, m.caseless0, m.lo1, m.caseless1, len(m.asciiUpper)-1, stopNonASCII)
	}
	return search.IndexAnchor(s, m.lo0, m.caseless0, stopNonASCII)
}

func (m *matcher) asciiLineMatch(ctx context.Context, line string) (int, int) {
	n := len(m.asciiUpper)
	gap := n - 1
	nextCheck := matchChunk
	for searchFrom := 0; searchFrom < len(line); {
		if searchFrom >= nextCheck {
			if ctx.Err() != nil {
				return -1, -1
			}
			nextCheck = searchFrom + matchChunk
		}
		winEnd := min(len(line), nextCheck)
		scanEnd := min(len(line), winEnd+gap)
		rel := m.findAnchor(line[searchFrom:scanEnd], true)
		if rel < 0 {
			searchFrom = winEnd
			continue
		}
		pos := searchFrom + rel
		if line[pos] >= utf8.RuneSelf {
			return m.literalMatchRunes(ctx, line)
		}
		if pos+n <= len(line) && asciiEqualUpper(line[pos:pos+n], m.asciiUpper) {
			end := pos + n
			if end < len(line) && line[end] >= utf8.RuneSelf {
				end = extendCombiningMarks(line, end)
			}
			return pos, end
		}
		searchFrom = pos + 1
	}
	return -1, -1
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

func extendCombiningMarks(s string, end int) int {
	for end < len(s) && s[end] >= utf8.RuneSelf {
		r, w := utf8.DecodeRuneInString(s[end:])
		if !unicode.Is(unicode.Mn, r) {
			break
		}
		end += w
	}
	return end
}

func (m *matcher) foldRuneInto(dst []rune, r rune) []rune {
	if m.stripMarks {
		return search.AppendFoldRune(dst, r)
	}
	return append(dst, search.FoldRune(r))
}

func (m *matcher) kmpStep(j int, rf rune) int {
	for j > 0 && m.literal[j] != rf {
		j = m.failure[j-1]
	}
	if m.literal[j] == rf {
		j++
	}
	return j
}

func (m *matcher) literalMatchRunes(ctx context.Context, line string) (int, int) {
	n := len(m.literal)
	if n == 0 || len(m.failure) < n {
		return -1, -1
	}
	var originStack [64]int
	var origin []int
	if n <= len(originStack) {
		origin = originStack[:n]
	} else {
		origin = make([]int, n)
	}
	var fbuf [8]rune
	j, emitted, nextCheck := 0, 0, matchChunk
	for pos := 0; pos < len(line); {
		if pos >= nextCheck {
			if ctx.Err() != nil {
				return -1, -1
			}
			nextCheck = pos + matchChunk
		}
		r, w := utf8.DecodeRuneInString(line[pos:])
		for _, rf := range m.foldRuneInto(fbuf[:0], r) {
			origin[emitted%n] = pos
			j = m.kmpStep(j, rf)
			if j == n {
				start := origin[(emitted-n+1)%n]
				end := m.finishMatchEnd(line, pos+w)
				return start, end
			}
			emitted++
		}
		pos += w
	}
	return -1, -1
}

func (m *matcher) finishMatchEnd(line string, end int) int {
	if m.stripMarks && end < len(line) && line[end] >= utf8.RuneSelf {
		return extendCombiningMarks(line, end)
	}
	return end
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

func isNameSep(c rune) bool {
	return c == '_' || c == '.' || c == '/' || c == '-' || c == ' '
}

// nameScore prefers exact, prefix, adjacent, then separated letters. A miss
// on an identifier stays a miss when more letters are appended to the prompt.
func (m *matcher) nameScore(name string) int {
	if len(m.needle) == 0 {
		return 1
	}
	if m.asciiUpper != "" && search.IndexNonASCII(name) < 0 {
		return m.nameScoreASCII(name)
	}
	return m.nameScoreUnicode(name)
}

func asciiUpperByte(b byte) byte {
	if 'a' <= b && b <= 'z' {
		return b - ('a' - 'A')
	}
	return b
}

func isASCIIBoundary(prev, b byte, sep bool) bool {
	return sep || (prev >= 'a' && prev <= 'z' && b >= 'A' && b <= 'Z')
}

func (m *matcher) nameScoreASCII(name string) int {
	needle := m.asciiUpper
	if len(name) == len(needle) && asciiEqualUpper(name, needle) {
		return 10000
	}
	i, score, previous := 0, 0, -2
	prefix, boundary := true, true
	var prev byte
	for pos := range len(name) {
		b := name[pos]
		if asciiUpperByte(b) != needle[i] {
			prefix = false
			boundary = isNameSep(rune(b))
			prev = b
			continue
		}
		score += 3
		if isASCIIBoundary(prev, b, boundary) {
			score += 15
		}
		if previous == pos {
			score += 8
		}
		previous = pos + 1
		i++
		if i == len(needle) {
			if prefix {
				return 8000
			}
			return 3000 + min(score, 2000)
		}
		boundary = isNameSep(rune(b))
		prev = b
	}
	return 0
}

type unicodeNameScorer struct {
	needle   []rune
	i, score int
	previous int
	prefix   bool
	boundary bool
	matched  bool
	prevRune rune
}

func (u *unicodeNameScorer) step(pos, w int, c, fc rune) (int, bool) {
	if u.matched {
		// Trailing base runes remain after a prefix match, so it is not exact.
		return 8000, true
	}
	if fc != u.needle[u.i] {
		u.prefix = false
		u.boundary = isNameSep(c)
		u.prevRune = c
		return 0, false
	}
	u.score += 3
	if isWordBoundary(u.prevRune, c, u.boundary) {
		u.score += 15
	}
	if u.previous == pos {
		u.score += 8
	}
	u.previous = pos + w
	u.i++
	if u.i == len(u.needle) {
		if !u.prefix {
			return 3000 + min(u.score, 2000), true
		}
		u.matched = true
	}
	u.boundary = isNameSep(c)
	u.prevRune = c
	return 0, false
}

func (m *matcher) nameScoreUnicode(name string) int {
	st := unicodeNameScorer{
		needle:   m.needle,
		previous: -2,
		prefix:   true,
		boundary: true,
	}
	var fbuf [8]rune
	for pos := 0; pos < len(name); {
		c, w := utf8.DecodeRuneInString(name[pos:])
		for _, fc := range m.foldRuneInto(fbuf[:0], c) {
			if score, done := st.step(pos, w, c, fc); done {
				return score
			}
		}
		pos += w
	}
	if st.matched {
		return 10000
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
		return m.locateLinesASCII(ctx, body, true)
	}
	return m.locateLinesSlow(ctx, body)
}

// locateLinesPureASCII scans a body already known to contain only ASCII bytes.
func (m *matcher) locateLinesPureASCII(ctx context.Context, body string) (lineSpan, bool) {
	if m.pattern != nil || m.hasNewline || !m.stripMarks {
		return m.locateLines(ctx, body)
	}
	if len(m.literal) == 0 || m.asciiUpper == "" {
		// Pure-ASCII text cannot contain a non-ASCII literal.
		return lineSpan{}, false
	}
	return m.locateLinesASCII(ctx, body, false)
}

// locateLinesFolded searches a pre-folded copy (same line breaks as raw) and
// resolves exact byte offsets on the single matching line of raw.
func (m *matcher) locateLinesFolded(ctx context.Context, folded, raw string) (lineSpan, bool) {
	if m.pattern != nil || !m.stripMarks || m.hasNewline {
		return m.locateLinesSlow(ctx, raw)
	}
	needle := m.foldedUTF8
	if needle == "" {
		return lineSpan{}, false
	}
	gap := len(needle) - 1
	nextCheck := 0
	for searchFrom := 0; searchFrom < len(folded); {
		if searchFrom >= nextCheck {
			if ctx.Err() != nil {
				return lineSpan{}, false
			}
			nextCheck = searchFrom + matchChunk
		}
		winEnd := min(len(folded), nextCheck)
		scanEnd := min(len(folded), winEnd+gap)
		rel := indexExactSIMD(folded[searchFrom:scanEnd], needle)
		if rel < 0 {
			searchFrom = winEnd
			continue
		}
		pos := searchFrom + rel
		lineNum := 1 + strings.Count(folded[:pos], "\n")
		rawLine, lineStart := sliceLineByNumber(raw, lineNum)
		if start, end := m.literalMatchRunes(ctx, rawLine); start >= 0 {
			return lineSpan{line: rawLine, lineNum: lineNum, offset: lineStart, start: start, end: end}, true
		}
		searchFrom = pos + 1
	}
	return lineSpan{}, false
}

func indexExactSIMD(s, needle string) int {
	n := len(needle)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return strings.IndexByte(s, needle[0])
	}
	b0, b1 := needle[0], needle[n-1]
	gap := n - 1
	for off := 0; off+n <= len(s); {
		rel := search.IndexAnchorPair(s[off:], b0, true, b1, true, gap, false)
		if rel < 0 {
			return -1
		}
		pos := off + rel
		if s[pos:pos+n] == needle {
			return pos
		}
		off = pos + 1
	}
	return -1
}

func sliceLineByNumber(body string, targetLine int) (line string, lineStart int) {
	for cur := 1; cur < targetLine && lineStart < len(body); cur++ {
		nl := strings.IndexByte(body[lineStart:], '\n')
		if nl < 0 {
			lineStart = len(body)
			break
		}
		lineStart += nl + 1
	}
	raw, _, hasNL := strings.Cut(body[lineStart:], "\n")
	line = raw
	if hasNL {
		line = strings.TrimSuffix(line, "\r")
	}
	return line, lineStart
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

func (m *matcher) locateLinesASCII(ctx context.Context, body string, stopNonASCII bool) (lineSpan, bool) {
	gap := len(m.asciiUpper) - 1
	nextCheck := 0
	for searchFrom := 0; searchFrom < len(body); {
		if searchFrom >= nextCheck {
			if ctx.Err() != nil {
				return lineSpan{}, false
			}
			nextCheck = searchFrom + matchChunk
		}
		winEnd := min(len(body), nextCheck)
		rel := m.findAnchor(body[searchFrom:min(len(body), winEnd+gap)], stopNonASCII)
		if rel < 0 {
			searchFrom = winEnd
			continue
		}
		span, nextFrom, matched := m.verifyAnchorHit(ctx, body, searchFrom+rel, stopNonASCII)
		if matched {
			return span, true
		}
		searchFrom = nextFrom
	}
	return lineSpan{}, false
}

func (m *matcher) verifyAnchorHit(ctx context.Context, body string, pos int, stopNonASCII bool) (lineSpan, int, bool) {
	if stopNonASCII && body[pos] >= utf8.RuneSelf {
		line, lineStart, rawEnd := sliceEnclosingLine(body, pos)
		if start, end := m.literalMatchRunes(ctx, line); start >= 0 {
			lineNum := 1 + strings.Count(body[:lineStart], "\n")
			return lineSpan{line: line, lineNum: lineNum, offset: lineStart, start: start, end: end}, 0, true
		}
		return lineSpan{}, rawEnd + 1, false
	}
	n := len(m.asciiUpper)
	if pos+n <= len(body) && asciiEqualUpper(body[pos:pos+n], m.asciiUpper) {
		line, lineStart, _ := sliceEnclosingLine(body, pos)
		start := pos - lineStart
		end := start + n
		if stopNonASCII && end < len(line) && line[end] >= utf8.RuneSelf {
			end = extendCombiningMarks(line, end)
		}
		lineNum := 1 + strings.Count(body[:lineStart], "\n")
		return lineSpan{line: line, lineNum: lineNum, offset: lineStart, start: start, end: end}, 0, true
	}
	return lineSpan{}, pos + 1, false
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
	for steps := 0; left > 0 && left < len(line) && !utf8.RuneStart(line[left]) && steps < utf8.UTFMax-1; steps++ {
		left--
	}
	right := min(len(line), left+384)
	for steps := 0; right < len(line) && !utf8.RuneStart(line[right]) && steps < utf8.UTFMax-1; steps++ {
		right++
	}
	pos := offset + start
	anchor := max(0, pos-1024)
	for steps := 0; anchor > 0 && anchor < len(body) && !utf8.RuneStart(body[anchor]) && steps < utf8.UTFMax-1; steps++ {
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
