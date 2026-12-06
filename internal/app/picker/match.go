// Package picker matches and ranks results for a single Search Everywhere panel.
package picker

import (
	"cmp"
	"container/heap"
	"context"
	"errors"
	"io"
	"os"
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
	Prompt  string
	Mode    Mode
	Sources Source
	Regex   bool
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
	Key                                     Key
	Title, Detail, Excerpt                  string
	Line, Start, End, Column                int
	Score                                   int
	Field                                   Field
	MetadataPath                            string
	headerBytes, previewOffset, previewLine int
	// Locators used when opening or previewing a row.
	FileID, Path, JobType string
	queryVersion          os.FileInfo
	RunID                 int64
	Object                catalog.SearchHit
}

// Job returns the remote identity of a job hit.
func (k Key) Job() bq.JobRef {
	return bq.JobRef{Project: k.Project, Location: k.Dataset, JobID: k.Name}
}

type matcher struct {
	Request
	pattern *regexp.Regexp
	needle  []rune
	literal []rune
	failure []int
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
	return m, nil
}

// Use the same simple case-fold equivalence classes as Go's regexp engine.
func foldLiteral(r rune) rune {
	if r < utf8.RuneSelf {
		if 'a' <= r && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	smallest := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		smallest = min(smallest, next)
	}
	return smallest
}

// Regex anchors and captures can depend on the entire line. A large
// regex input is a single rune stream with cancellation points inside it.
const matchChunk = 64 << 10

type regexLine struct {
	ctx               context.Context
	text              string
	offset, nextCheck int
}

func (r *regexLine) ReadRune() (rune, int, error) {
	if r.offset == len(r.text) {
		return 0, 0, io.EOF
	}
	if r.offset >= r.nextCheck {
		if err := r.ctx.Err(); err != nil {
			return 0, 0, err
		}
		r.nextCheck = r.offset + matchChunk
	}
	value, width := utf8.DecodeRuneInString(r.text[r.offset:])
	r.offset += width
	return value, width, nil
}

// lineMatch returns the first byte range. Literal searches use the
// compiled prefix table and retain no scratch space proportional to a line.
func (m matcher) lineMatch(ctx context.Context, line string) (int, int) {
	if m.pattern != nil {
		var loc []int
		if len(line) < matchChunk {
			loc = m.pattern.FindStringIndex(line)
		} else {
			loc = m.pattern.FindReaderIndex(&regexLine{ctx: ctx, text: line})
			if ctx.Err() != nil {
				return -1, -1
			}
		}
		if loc != nil {
			return loc[0], loc[1]
		}
		return -1, -1
	}
	return m.literalMatch(ctx, line)
}

func (m matcher) literalMatch(ctx context.Context, line string) (int, int) {
	j, nextCheck := 0, matchChunk
	for pos, r := range line {
		if pos >= nextCheck {
			if ctx.Err() != nil {
				return -1, -1
			}
			nextCheck = pos + matchChunk
		}
		rFold := foldLiteral(r)
		for j > 0 && m.literal[j] != rFold {
			j = m.failure[j-1]
		}
		if m.literal[j] != rFold {
			continue
		}
		j++
		if j == len(m.literal) {
			_, width := utf8.DecodeRuneInString(line[pos:])
			start, end := pos, pos+width
			for left := j - 1; left > 0; left-- {
				_, width = utf8.DecodeLastRuneInString(line[:start])
				start -= width
			}
			return start, end
		}
	}
	return -1, -1
}

// nameScore prefers exact, prefix, adjacent, then separated letters. A miss
// on an identifier stays a miss when more letters are appended to the prompt.
func (m matcher) nameScore(name string) int {
	if len(m.needle) == 0 {
		return 1
	}
	if strings.EqualFold(name, m.Prompt) {
		return 10000
	}
	i, score, previous := 0, 0, -2
	prefix, boundary := true, true
	for pos, c := range name {
		if foldLiteral(c) == m.needle[i] {
			score += 3
			if boundary {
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
		} else {
			prefix = false
		}
		boundary = c == '_' || c == '.' || c == '/' || c == '-' || c == ' '
	}
	return 0
}

func (m matcher) contentMatch(ctx context.Context, body string, h Hit) (Hit, bool) {
	return m.matchLines(ctx, body, h, false)
}

func (m matcher) matchLines(ctx context.Context, body string, h Hit, partial bool) (Hit, bool) {
	if m.pattern == nil && len(m.literal) == 0 {
		return h, false
	}
	n, offset, nextCheck := 0, 0, 0
	for raw := range strings.SplitSeq(body, "\n") {
		if offset >= nextCheck {
			if ctx.Err() != nil {
				return h, false
			}
			nextCheck = offset + matchChunk
		}
		n++
		last := offset+len(raw) == len(body)
		line := raw
		if !last || partial {
			// A trailing CR at the retention cut can also be half of CRLF.
			line = strings.TrimSuffix(line, "\r")
		}
		start, end := m.lineMatch(ctx, line)
		if start < 0 {
			offset += len(raw) + 1
			continue
		}
		// A regex that reaches an unknown suffix can depend on the next rune
		// or on an end anchor. Earlier matches have their right context.
		if partial && last && m.pattern != nil && end == len(line) && !m.matchesBeforeSuffix(ctx, line, start, end) {
			return h, false
		}
		return matchedLine(body, line, h, n, offset, start, end), true
	}
	return h, false
}

// Go regexp's zero-width assertions distinguish EOF, a newline and a word
// boundary. A complete line already handles the newline case. For a cut
// line, verify that the same match survives both possible next-rune classes.
func (m matcher) matchesBeforeSuffix(ctx context.Context, line string, start, end int) bool {
	for _, suffix := range []string{"a", "!"} {
		i, j := m.lineMatch(ctx, line+suffix)
		if i != start || j != end {
			return false
		}
	}
	return true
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

func better(a, b Hit) int {
	if d := cmp.Compare(b.Score, a.Score); d != 0 {
		return d
	}
	if d := cmp.Compare(a.Title, b.Title); d != 0 {
		return d
	}
	x, y := a.Key, b.Key
	return cmp.Or(cmp.Compare(x.Source, y.Source), cmp.Compare(x.Project, y.Project), cmp.Compare(x.Dataset, y.Dataset), cmp.Compare(x.Name, y.Name), cmp.Compare(x.FileID, y.FileID), cmp.Compare(x.Kind, y.Kind), cmp.Compare(y.ID, x.ID))
}
func (r *ranked) Len() int           { return len(r.hits) }
func (r *ranked) Less(i, j int) bool { return better(r.hits[i], r.hits[j]) > 0 }
func (r *ranked) Swap(i, j int) {
	r.hits[i], r.hits[j] = r.hits[j], r.hits[i]
	r.index[r.hits[i].Key] = i
	r.index[r.hits[j].Key] = j
}

func (r *ranked) Push(x any) {
	h, ok := x.(Hit)
	if !ok {
		panic("invalid ranked hit")
	}
	r.index[h.Key] = len(r.hits)
	r.hits = append(r.hits, h)
}

func (r *ranked) Pop() any {
	n := len(r.hits) - 1
	h := r.hits[n]
	delete(r.index, h.Key)
	r.hits[n] = Hit{}
	r.hits = r.hits[:n]
	return h
}

func (r *ranked) offer(h Hit) { r.offerLimit(h, resultLimit) }

func (r *ranked) offerLimit(h Hit, limit int) {
	if i, ok := r.index[h.Key]; ok {
		old := r.hits[i]
		if h.RunID != 0 && old.RunID == 0 {
			old.RunID = h.RunID
			r.hits[i] = old
		}
		if better(h, old) < 0 {
			if h.RunID == 0 {
				h.RunID = old.RunID
			}
			r.hits[i] = h
			heap.Fix(r, i)
		}
		return
	}
	if r.Len() == limit {
		if better(h, r.hits[0]) >= 0 {
			return
		}
		delete(r.index, r.hits[0].Key)
		r.hits[0] = h
		r.index[h.Key] = 0
		heap.Fix(r, 0)
		return
	}
	heap.Push(r, h)
}

func (r *ranked) sorted() []Hit {
	out := slices.Clone(r.hits)
	slices.SortFunc(out, better)
	return out
}

// rejected remembers only proven name misses. A cancelled pass may leave
// unknown entries clear; they are safely reconsidered on the next search.
type rejected struct {
	previous Request
	bits     []uint64
}

func (r *rejected) begin(q Request, n int) {
	size := (n + 63) / 64
	if q.Mode != r.previous.Mode || q.Sources != r.previous.Sources || !strings.HasPrefix(q.Prompt, r.previous.Prompt) {
		clear(r.bits)
	}
	if len(r.bits) < size {
		r.bits = append(r.bits, make([]uint64, size-len(r.bits))...)
	}
	r.previous = q
}
func (r *rejected) skip(i int) bool { return r.bits[i/64]&(1<<uint(i%64)) != 0 }
func (r *rejected) reject(i int)    { r.bits[i/64] |= 1 << uint(i%64) }
