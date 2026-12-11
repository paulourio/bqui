package picker

import (
	"context"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/search"
)

// Bounds of the bold match ranges in the result table: a cell shows at most
// MaxHighlightSpans ranges, found in its first MaxHighlightBytes bytes, for
// at most MaxHighlightTerms terms of the search. Text past the scan stays
// plain; the cell still shows all of it.
const (
	MaxHighlightTerms = 8
	MaxHighlightSpans = 16
	MaxHighlightBytes = 4 << 10
)

// ByteSpan is a range [Start, End) of bytes in a cell's text.
type ByteSpan struct{ Start, End int }

// Highlighter finds the parts of a result's text the search's positive
// terms match, ignoring case and accents as the search does. The zero
// value finds nothing. It is immutable and safe to share.
type Highlighter struct {
	terms []matcher
}

// NewHighlighter compiles the positive terms of r's prompt: bare words,
// phrases and qualifier values (the j: value bolds inside a job ID, the
// tb: value inside a table name). Negated terms bold nothing. A regular
// expression search highlights what the expression matches.
func NewHighlighter(r Request) Highlighter {
	if len(r.Prompt) > maxPromptBytes {
		return Highlighter{}
	}

	if r.Mode == SQL || r.Mode == Metadata {
		m, err := compile(Request{Prompt: r.Prompt, Mode: SQL, Regex: r.Regex})
		if err != nil || (m.pattern == nil && len(m.literal) == 0) {
			return Highlighter{}
		}

		return Highlighter{terms: []matcher{m}}
	}

	var h Highlighter

	seen := make(map[string]bool)

	// Every qualifier's value shows as typed in some column, so only the
	// text and its polarity matter here.
	for _, t := range search.Parse(r.Prompt, Grammar).Terms() {
		// Windows never appear as text.
		if t.Negated || t.Text == "" || t.Field == "past" || t.Field == "between" || seen[t.Text] || len(h.terms) == MaxHighlightTerms {
			continue
		}

		seen[t.Text] = true

		m, err := compile(Request{Prompt: t.Text, Mode: SQL})
		if err == nil && len(m.literal) > 0 {
			h.terms = append(h.terms, m)
		}
	}

	return h
}

// Spans returns the sorted, disjoint byte ranges of text that the terms
// match; overlapping and touching matches merge. See the Max* bounds.
func (h Highlighter) Spans(text string) []ByteSpan {
	if len(h.terms) == 0 || text == "" {
		return nil
	}

	if len(text) > MaxHighlightBytes {
		text = text[:runeStart(text, MaxHighlightBytes)]
	}

	var found []ByteSpan

	ctx := context.Background()

	for i := range h.terms {
		m := &h.terms[i]

		for at := 0; at < len(text) && len(found) < 4*MaxHighlightSpans; {
			start, end := m.lineMatch(ctx, text[at:])
			if start < 0 {
				break
			}

			if end <= start {
				// An empty regular-expression match: step over one rune.
				_, w := utf8.DecodeRuneInString(text[at+start:])
				at += start + max(w, 1)

				continue
			}

			found = append(found, ByteSpan{at + start, at + end})
			at += end
		}
	}

	return mergeSpans(found)
}

// mergeSpans sorts spans, merges overlapping or touching ones and keeps the
// first MaxHighlightSpans.
func mergeSpans(spans []ByteSpan) []ByteSpan {
	if len(spans) == 0 {
		return nil
	}

	// Insertion sort: at most 4*MaxHighlightSpans per term, few terms.
	for i := 1; i < len(spans); i++ {
		for j := i; j > 0 && spans[j].Start < spans[j-1].Start; j-- {
			spans[j], spans[j-1] = spans[j-1], spans[j]
		}
	}

	out := spans[:1]

	for _, s := range spans[1:] {
		last := &out[len(out)-1]
		if s.Start <= last.End {
			last.End = max(last.End, s.End)

			continue
		}

		if len(out) == MaxHighlightSpans {
			break
		}

		out = append(out, s)
	}

	return out
}

// runeStart returns the largest index <= n at a rune boundary of s (bounded to
// utf8.UTFMax-1 steps on invalid UTF-8).
func runeStart(s string, n int) int {
	for steps := 0; n > 0 && n < len(s) && !utf8.RuneStart(s[n]) && steps < utf8.UTFMax-1; steps++ {
		n--
	}

	return n
}

// Cut is one piece of a cell's text: bold when a search term matched it.
type Cut struct {
	Text string
	Bold bool
}

// Cuts splits text into plain and bold pieces at spans (from Spans); nil
// when nothing is bold.
func Cuts(text string, spans []ByteSpan) []Cut {
	if len(spans) == 0 {
		return nil
	}

	var (
		out []Cut
		at  int
	)

	for _, s := range spans {
		if s.Start < at || s.End > len(text) {
			break
		}

		if s.Start > at {
			out = append(out, Cut{Text: text[at:s.Start]})
		}

		out = append(out, Cut{Text: text[s.Start:s.End], Bold: true})
		at = s.End
	}

	if at < len(text) {
		out = append(out, Cut{Text: text[at:]})
	}

	return out
}
