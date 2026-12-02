package sqlorder

import (
	"regexp"
	"slices"
	"strings"

	"github.com/goccy/go-googlesql"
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
// the grid's NULL order. A query bqui cannot be sure of, or an ORDER BY
// with an ordinal key, is refused with a *RefusalError. Plan checks its own
// result: the edited SQL must parse and return that column's order.
func Plan(sql string, path []string, desc bool) ([]Edit, error) {
	if len(path) == 0 {
		return nil, errUnplaced
	}

	lq, err := parseLast(sql)
	if err != nil {
		return nil, err
	}

	if nerr := lq.checkNamed(path[0]); nerr != nil {
		return nil, nerr
	}

	edits, err := lq.plan(path, desc)
	if err != nil {
		return nil, err
	}

	slices.SortFunc(edits, func(a, b Edit) int { return a.Start - b.Start })

	after := Apply(sql, edits)
	if o := Analyze(after); !o.Sure || len(o.Keys) == 0 || !samePath(o.Keys[0].Path, path) || o.Keys[0].Desc != desc {
		return nil, errUnplaced
	}

	return edits, nil
}

func (lq *lastQuery) plan(path []string, desc bool) ([]Edit, error) {
	kw := lq.keywordCase()
	key := quotePath(path) + kw.dir(desc)
	_, fromQuery := lq.expr.(*googlesql.ASTFromQuery)

	if n := len(lq.pipes); n > 0 {
		switch p := lq.pipes[n-1].(type) {
		case *googlesql.ASTPipeOrderBy:
			for _, c := range children(p) {
				if ob, ok := c.(*googlesql.ASTOrderBy); ok {
					return lq.rewrite(lq.keysOf(ob), key, path)
				}
			}
		case *googlesql.ASTPipeAggregate:
			if keys, cuts := lq.aggregateOrder(p); len(keys) > 0 {
				return lq.reorderAggregate(keys, cuts, key, path, kw), nil
			}
		}

		return []Edit{lq.appendStep(kw.word("|> ORDER BY ") + key)}, nil
	}

	switch {
	case fromQuery || lq.limit != nil:
		return []Edit{lq.appendStep(kw.word("|> ORDER BY ") + key)}, nil
	case lq.orderBy != nil:
		return lq.rewrite(lq.keysOf(lq.orderBy), key, path)
	default:
		return []Edit{lq.appendStep(kw.word("ORDER BY ") + key)}, nil
	}
}

// rewrite puts key first in an ORDER BY's keys, dropping the clicked
// column's old key and keeping the others byte for byte.
func (lq *lastQuery) rewrite(keys []keyNode, key string, path []string) ([]Edit, error) {
	if len(keys) == 0 {
		return nil, errUnplaced
	}

	parts := []string{key}

	for _, k := range keys {
		switch {
		case k.Ordinal > 0:
			return nil, &RefusalError{"its ORDER BY names a column by position"}
		case samePath(k.Path, path):
		default:
			parts = append(parts, lq.sql[k.start:k.end])
		}
	}

	return []Edit{{Start: keys[0].start, End: keys[len(keys)-1].end, Text: strings.Join(parts, ", ")}}, nil
}

// reorderAggregate drops a pipe AGGREGATE's ordering and appends a |>
// ORDER BY with key first and the AGGREGATE's former keys after it.
func (lq *lastQuery) reorderAggregate(keys []keyNode, cuts [][2]int, key string, path []string, kw keywords) []Edit {
	parts := []string{key}

	for _, k := range keys {
		if k.Path != nil && !samePath(k.Path, path) {
			parts = append(parts, quotePath(k.Path)+kw.dir(k.Desc))
		}
	}

	edits := make([]Edit, 0, len(cuts)+1)
	for _, c := range cuts {
		if c[1] > c[0] {
			edits = append(edits, Edit{Start: c[0], End: c[1]})
		}
	}

	return append(edits, lq.appendStep(kw.word("|> ORDER BY ")+strings.Join(parts, ", ")))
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
