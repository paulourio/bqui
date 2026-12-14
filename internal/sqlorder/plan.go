package sqlorder

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlast"
)

// Edit replaces sql[Start:End] (bytes) with Text.
type Edit struct {
	Start, End int
	Text       string
}

// Apply applies edits, sorted and not overlapping, to sql.
func Apply(sql string, edits []Edit) string {
	var b strings.Builder

	at := 0

	for _, e := range edits {
		b.WriteString(sql[at:e.Start])
		b.WriteString(e.Text)
		at = e.End
	}

	b.WriteString(sql[at:])

	return b.String()
}

var errUnplaced = &RefusalError{"bqui could not place the ORDER BY"}

// Plan returns the edits that make sql's result come back sorted by the
// column at path, descending or not, keeping the other ordering keys
// after it. It edits the script's last statement only:
//
//  1. A pipe query whose last step is |> ORDER BY: rewrite that step.
//  2. A pipe query whose last step is anything else: append |> ORDER BY.
//  3. A query without LIMIT: rewrite its ORDER BY, or add one.
//  4. A query with LIMIT: append |> ORDER BY, which keeps the rows the
//     LIMIT selects.
//  5. A last |> AGGREGATE that orders its output: drop that ordering and
//     append |> ORDER BY with the column first and the AGGREGATE's keys
//     after it.
//
// Ascending writes BigQuery's default (no ASC), so the next run matches
// the grid's NULL order. Positional keys in an existing ORDER BY (such as
// ORDER BY 1, 2) are deduplicated when they match the clicked column and
// kept byte for byte otherwise. A query bqui cannot be sure of is refused
// with a *RefusalError. Plan checks its own result: the edited SQL must
// parse and return that column's order.
func Plan(sql string, path []string, desc bool) ([]Edit, error) {
	return planWithOrdinal(sql, path, 0, desc)
}

func planWithOrdinal(sql string, path []string, ordinal int, desc bool) ([]Edit, error) {
	if len(path) == 0 {
		return nil, errUnplaced
	}

	var (
		edits []Edit
		byOrd int
	)

	err := withLast(sql, func(lq *lastQuery) error {
		path = lq.collapseDotted(path)

		var err error

		byOrd, err = lq.keyFor(path, ordinal)
		if err != nil {
			return err
		}

		edits, err = lq.plan(path, ordinal, byOrd, desc)

		return err
	})
	if err != nil {
		return nil, err
	}

	slices.SortFunc(edits, func(a, b Edit) int { return a.Start - b.Start })

	if !leadsWith(Apply(sql, edits), path, byOrd, desc) {
		return nil, errUnplaced
	}

	return edits, nil
}

// leadsWith reports whether sql surely returns its rows ordered first by
// path (by the 1-based position byOrd when it is not 0), descending or
// not (whatever its COLLATE or NULLS).
func leadsWith(sql string, path []string, byOrd int, desc bool) bool {
	var lead *Key

	if err := withLast(sql, func(lq *lastQuery) error {
		if keys := lq.orderKeys(); len(keys) > 0 {
			lead = &keys[0].Key
		}

		return nil
	}); err != nil {
		return false
	}

	if lead == nil || lead.Desc != desc {
		return false
	}

	if byOrd > 0 {
		return lead.Path == nil && lead.Ordinal == byOrd
	}

	return samePath(lead.Path, path)
}

// plan writes the key by name, or by its position byOrd when that is not
// 0 (keyFor).
func (lq *lastQuery) plan(path []string, ordinal, byOrd int, desc bool) ([]Edit, error) {
	kw := lq.keywordCase()

	name := quotePath(path)
	if byOrd > 0 {
		name = strconv.Itoa(byOrd)
	}

	key := name + kw.dir(desc)
	_, fromQuery := lq.expr.(*googlesql.ASTFromQuery)

	if n := len(lq.pipes); n > 0 {
		switch p := lq.pipes[n-1].(type) {
		case *googlesql.ASTPipeOrderBy:
			for _, c := range sqlast.Children(p) {
				if ob, ok := c.(*googlesql.ASTOrderBy); ok {
					return lq.rewrite(lq.keysOf(ob), name, path, ordinal, byOrd, desc, kw)
				}
			}
		case *googlesql.ASTPipeAggregate:
			if keys, cuts := lq.aggregateOrder(p); len(keys) > 0 {
				return lq.reorderAggregate(keys, cuts, key, path, byOrd, kw)
			}
		}

		return []Edit{lq.appendStep(kw.word("|> ORDER BY ") + key)}, nil
	}

	switch {
	case fromQuery || lq.limit != nil || lq.selectWithoutFrom():
		// A SELECT without FROM cannot have an ORDER BY; a pipe step can.
		return []Edit{lq.appendStep(kw.word("|> ORDER BY ") + key)}, nil
	case lq.orderBy != nil:
		return lq.rewrite(lq.keysOf(lq.orderBy), name, path, ordinal, byOrd, desc, kw)
	default:
		return []Edit{lq.appendStep(kw.word("ORDER BY ") + key)}, nil
	}
}

// selectWithoutFrom reports a query that is one SELECT with no FROM
// clause.
func (lq *lastQuery) selectWithoutFrom() bool {
	sel, ok := lq.expr.(*googlesql.ASTSelect)
	if !ok {
		return false
	}

	for _, c := range sqlast.Children(sel) {
		if _, ok := c.(*googlesql.ASTFromClause); ok {
			return false
		}
	}

	return true
}

// rewrite puts the clicked column (written name) first in an ORDER BY's
// keys, dropping its old key (by name or ordinal, keeping that key's
// COLLATE) and keeping the others byte for byte. The text between keys
// (the commas, line breaks and comments) stays where it was: dropping a
// key drops a plain "," beside it, never a comment (orderSlots).
func (lq *lastQuery) rewrite(keys []keyNode, name string, path []string, ordinal, byOrd int, desc bool, kw keywords) ([]Edit, error) {
	if len(keys) == 0 {
		return nil, errUnplaced
	}

	first := name + kw.dir(desc)
	slots := make([]orderSlot, 0, 2*len(keys)-1)

	for i, k := range keys {
		if i > 0 {
			sep := lq.sql[keys[i-1].end:k.start]
			if commaAt(sep) < 0 {
				return nil, errUnplaced
			}

			slots = append(slots, orderSlot{text: sep, sep: true})
		}

		if lq.sameKey(k, path, ordinal, byOrd) {
			if k.collate != "" {
				first = name + " " + k.collate + kw.dir(desc)
			}

			slots = append(slots, orderSlot{dropped: true})

			continue
		}

		slots = append(slots, orderSlot{text: lq.sql[k.start:k.end], key: true})
	}

	var b strings.Builder

	b.WriteString(first)

	rest := joinSlots(dropKeys(slots))
	if rest.keys > 0 {
		b.WriteString(", ")
	} else if rest.text != "" && !strings.HasPrefix(rest.text, "\n") {
		b.WriteByte(' ')
	}

	b.WriteString(rest.text)

	return []Edit{{Start: keys[0].start, End: keys[len(keys)-1].end, Text: b.String()}}, nil
}

// orderSlot is one piece of an ORDER BY's key list: a key, the separator
// between two keys (a comma with any blanks and comments), a separator
// whose comma went with a dropped key (loose text), or a dropped key.
type orderSlot struct {
	text     string
	key, sep bool
	dropped  bool
}

// dropKeys removes the dropped keys, each with one separator beside it:
// a plain "," when one side has it; when both sides hold comments, the
// two join under one comma; a lone separator with a comment loses only
// its comma. No comment is lost.
func dropKeys(slots []orderSlot) []orderSlot {
	for i := 0; i < len(slots); i++ {
		if !slots[i].dropped {
			continue
		}

		hasL := i > 0 && slots[i-1].sep
		hasR := i+1 < len(slots) && slots[i+1].sep

		switch {
		case hasL && plainSep(slots[i-1].text):
			slots = slices.Delete(slots, i-1, i+1)
			i -= 2
		case hasR && plainSep(slots[i+1].text):
			slots = slices.Delete(slots, i, i+2)
			i--
		case hasL && hasR:
			slots[i-1].text += strings.TrimLeft(stripComma(slots[i+1].text), " \t")
			slots = slices.Delete(slots, i, i+2)
			i--
		case hasL:
			slots[i-1] = orderSlot{text: strings.TrimRight(stripComma(slots[i-1].text), " \t")}
			slots = slices.Delete(slots, i, i+1)
			i--
		case hasR:
			slots[i+1] = orderSlot{text: stripComma(slots[i+1].text)}
			slots = slices.Delete(slots, i, i+1)
			i--
		default:
			slots = slices.Delete(slots, i, i+1)
			i--
		}
	}

	return slots
}

type joined struct {
	text string
	keys int
}

// joinSlots writes the slots left after dropKeys; loose text at the
// start loses its leading blanks, since the clicked key and its own
// separator go before it.
func joinSlots(slots []orderSlot) joined {
	var (
		b strings.Builder
		n int
	)

	for i, s := range slots {
		t := s.text
		if i == 0 {
			t = strings.TrimLeft(t, " \t")
		}

		if s.key {
			n++
		}

		b.WriteString(t)
	}

	return joined{text: b.String(), keys: n}
}

// plainSep reports a separator that is a comma and blanks only.
func plainSep(sep string) bool {
	return strings.TrimSpace(sep) == ","
}

// stripComma removes a separator's comma, keeping its comments.
func stripComma(sep string) string {
	i := commaAt(sep)
	if i < 0 {
		return sep
	}

	j := i + 1
	if j < len(sep) && sep[j] == ' ' && i > 0 && strings.ContainsRune(" \t\n", rune(sep[i-1])) {
		j++ // "  , b" keeps the line's indent, not one blank more
	}

	return sep[:i] + sep[j:]
}

// commaAt returns the byte offset of the one comma in sep, the text
// between two ORDER BY keys, skipping comments; -1 when sep holds
// anything but blanks, comments and exactly one comma.
func commaAt(sep string) int {
	at := -1

	for i := 0; i < len(sep); {
		switch {
		case sep[i] == ' ' || sep[i] == '\t' || sep[i] == '\n' || sep[i] == '\r':
			i++
		case sep[i] == ',':
			if at >= 0 {
				return -1
			}

			at = i
			i++
		case sep[i] == '#' || strings.HasPrefix(sep[i:], "--"):
			nl := strings.IndexByte(sep[i:], '\n')
			if nl < 0 {
				return -1 // a line comment the key list does not end
			}

			i += nl + 1
		case strings.HasPrefix(sep[i:], "/*"):
			end := strings.Index(sep[i+2:], "*/")
			if end < 0 {
				return -1
			}

			i += end + 4
		default:
			return -1
		}
	}

	return at
}

// sameKey reports whether an existing ORDER BY key refers to the column
// being sorted (path, and optional 1-based top-level position ordinal).
// A column named by its position (byOrd, because its name is not unique)
// matches only the key at that position.
func (lq *lastQuery) sameKey(k keyNode, path []string, ordinal, byOrd int) bool {
	if byOrd > 0 {
		return k.Ordinal == byOrd
	}

	if samePath(k.Path, path) {
		return true
	}

	if k.Ordinal <= 0 || len(path) != 1 {
		return false
	}

	if name, known := lq.ordinalName(k.Ordinal); known {
		return name != "" && strings.EqualFold(name, path[0])
	}

	return ordinal > 0 && k.Ordinal == ordinal
}

// reorderAggregate drops a pipe AGGREGATE's ordering and appends a |>
// ORDER BY with key first and the AGGREGATE's former keys after it, each
// with its direction and NULLS as written. An unnamed ordered item (an
// expression without alias) cannot move, so it refuses the edit. A
// column named by position (byOrd) drops no key by name: the name is
// not unique, so keys that repeat it are refused as ambiguous.
func (lq *lastQuery) reorderAggregate(keys []keyNode, cuts [][2]int, key string, path []string, byOrd int, kw keywords) ([]Edit, error) {
	parts := []string{key}
	seen := make(map[string]bool, len(keys))

	for _, k := range keys {
		switch {
		case k.Path == nil:
			return nil, &RefusalError{"the AGGREGATE orders by an expression without a name"}
		case byOrd == 0 && samePath(k.Path, path):
		default:
			lower := strings.ToLower(k.Path[0])
			if seen[lower] {
				return nil, errAmbiguous
			}

			seen[lower] = true

			if k.suffix != "" {
				parts = append(parts, quotePath(k.Path)+" "+k.suffix)
			} else {
				parts = append(parts, quotePath(k.Path))
			}
		}
	}

	edits := make([]Edit, 0, len(cuts)+1)
	for _, c := range cuts {
		if c[1] > c[0] {
			edits = append(edits, Edit{Start: c[0], End: c[1]})
		}
	}

	return append(edits, lq.appendStep(kw.word("|> ORDER BY ")+strings.Join(parts, ", "))), nil
}

// appendStep adds text after the query: on its own line, at the query's
// first-line indentation, in a multi-line query; after a space otherwise.
// It goes before any ";" or trailing comment.
func (lq *lastQuery) appendStep(text string) Edit {
	sep := " "

	if strings.Contains(lq.sql[lq.start:lq.end], "\n") {
		line := strings.LastIndexByte(lq.sql[:lq.start], '\n') + 1
		indent := lq.sql[line:lq.start]

		if strings.TrimLeft(indent, " \t") != "" {
			indent = ""
		}

		sep = "\n" + indent
	}

	return Edit{Start: lq.end, End: lq.end, Text: sep + text}
}

// keywords writes keywords in the query's case: lower case when its first
// keyword is.
type keywords struct{ lower bool }

var firstWord = regexp.MustCompile(`^[A-Za-z]+`)

func (lq *lastQuery) keywordCase() keywords {
	w := firstWord.FindString(lq.sql[lq.start:lq.end])

	return keywords{lower: w != "" && w == strings.ToLower(w)}
}

func (k keywords) word(s string) string {
	if k.lower {
		return strings.ToLower(s)
	}

	return s
}

func (k keywords) dir(desc bool) string {
	if desc {
		return k.word(" DESC")
	}

	return ""
}

// PlanAt is Plan for sql that follows indent on its line in the document
// (the blanks a run trims): a line the edit adds keeps the query's
// indentation. The edits are offsets in sql.
func PlanAt(sql, indent string, path []string, desc bool) ([]Edit, error) {
	return PlanAtOrdinal(sql, indent, path, 0, desc)
}

// PlanAtOrdinal is PlanAt when the caller also knows the clicked column's
// 1-based top-level position in the result (0 when unknown or a struct
// leaf), so ordinal ORDER BY keys can be deduplicated even across SELECT *.
func PlanAtOrdinal(sql, indent string, path []string, ordinal int, desc bool) ([]Edit, error) {
	edits, err := planWithOrdinal(indent+sql, path, ordinal, desc)
	if err != nil {
		return nil, err
	}

	for i := range edits {
		edits[i].Start -= len(indent)
		edits[i].End -= len(indent)

		if edits[i].Start < 0 {
			return nil, errUnplaced
		}
	}

	return edits, nil
}
