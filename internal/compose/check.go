package compose

import (
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang/formatter"
)

// Checked is an edit after the parse check and the formatting.
type Checked struct {
	Edit Edit
	// ParseError is set when the statement parsed before the edit and
	// does not after it; it is the parser's first line.
	ParseError string
	// Formatted reports that bqlang's formatter rewrote the answer.
	Formatted bool
	// Regions counts the parts of the snapshot that were parsed, Bytes
	// their size and Statements the statements the prompt knew, for the
	// log.
	Regions, Bytes, Statements int
	// Pairs holds each checked statement region's before and after SQL for
	// the optional BigQuery dry-run check.
	Pairs []StatementPair
}

// Check parses the statements the edit touches, before and after, and
// formats the answer with bqlang's formatter when format (the
// format_result setting) is on. A statement that did not parse before is
// not checked, so the check never blocks work on a draft. Template tags
// go through bqlang's template support. opts are the query's print
// options (nil for the defaults).
//
// Formatting is a best effort and never reports an error: text that does
// not parse stays as the model wrote it.
//   - An answer that replaces the whole query, a document answer or an
//     edit whose target is all of it but blank space and semicolons, is
//     formatted whole, up to wholeFormatBytes.
//   - Otherwise an edit inside the prompt's statement (an insert, a
//     selection or the statement) is formatted as that statement.
//   - A document answer over wholeFormatBytes, or one whose query does
//     not parse whole, is formatted on the statements it changes.
//   - A fragment outside a known statement stays as written.
//
// A document answer is checked on the statements it changes, not the
// whole query, when the prompt knows the statements: on a large query
// that is a few statements instead of all of them.
//
// The formatter runs bqlang's parser, which can take a while on a first
// call, so Check never runs on the main thread.
func Check(p Prompt, e Edit, scope Scope, opts *formatter.PrintOptions, format bool) Checked {
	out := Checked{Edit: e, Statements: len(p.statements)}
	doc := p.Apply(e)

	var pairs []regionPair

	inStatement := false
	if st := p.statement; scope != ScopeDocument && !st.Empty() && st.contains(e.Target) {
		pairs, inStatement = []regionPair{{st, Span{st.Start, len(doc) - (len(p.doc) - st.End)}}}, true
	} else {
		pairs = p.changedRegions(doc)
	}

	texts := make([]string, len(pairs))
	out.Pairs = make([]StatementPair, 0, len(pairs))

	for i, pr := range pairs {
		before, after := p.doc[pr.before.Start:pr.before.End], doc[pr.after.Start:pr.after.End]
		texts[i] = after
		out.Regions++
		out.Bytes += len(before)

		text, parseErr, ok := checkRegion(before, after, opts, format)
		if parseErr != "" {
			out.ParseError = parseErr

			return out
		}

		if ok {
			texts[i] = text
		}

		out.Pairs = append(out.Pairs, StatementPair{Before: before, After: texts[i]})
	}

	if format && p.replacesAll(e) && len(doc) <= wholeFormatBytes {
		if text, ok := formatWhole(doc, opts); ok {
			if text != doc {
				out.Edit, out.Formatted = Edit{Span{0, len(p.doc)}, text}, true
			}

			return out
		}
	}

	spliced, changed := splice(doc, pairs, texts)

	switch {
	case !changed:
	case inStatement:
		out.Edit, out.Formatted = Edit{p.statement, texts[0]}, true
	case scope == ScopeDocument:
		out.Edit.Text, out.Formatted = spliced, true
	default:
		// A fragment outside a known statement stays as written.
	}

	return out
}

// splice puts texts in place of the regions of doc they belong to;
// changed reports that any differs from its region.
func splice(doc string, pairs []regionPair, texts []string) (out string, changed bool) {
	var b strings.Builder

	at := 0
	for i, pr := range pairs {
		changed = changed || texts[i] != doc[pr.after.Start:pr.after.End]

		b.WriteString(doc[at:pr.after.Start])
		b.WriteString(texts[i])
		at = pr.after.End
	}

	b.WriteString(doc[at:])

	return b.String(), changed
}

// checkRegion parses one region before and after the edit. parseErr is
// set when it held a statement that parsed before and does not after.
// ok reports that text is the formatted answer: format is on and the
// answer parses.
func checkRegion(before, after string, opts *formatter.PrintOptions, format bool) (text, parseErr string, ok bool) {
	// Large inputs parse only after the last parse's memory is free, so
	// two trees never need the parser's memory at once.
	large := len(before)+len(after) >= releaseBytes
	if large {
		releaseParses()
	}

	_, errBefore := formatter.Format(before, opts)

	if large {
		releaseParses()
	}

	fmtAfter, err := formatter.Format(after, opts)
	if err != nil {
		// Blank text parses, but holds no statement the edit could break.
		if errBefore == nil && strings.TrimSpace(before) != "" {
			return "", parseMessage(err), false
		}

		return "", "", false // a draft that still does not parse
	}

	if !format {
		return "", "", false
	}

	text = fitFormatted(after, fmtAfter)
	if !keepsTerminator(after, text, opts) {
		return "", "", false // the answer stays as written
	}

	return text, "", true
}

// keepsTerminator reports whether fitted still ends its last statement
// where the answer did. fitFormatted restores a final semicolon only when
// it is the answer's last character; one followed by a comment, as in
// "SELECT 2; -- note", is lost by the formatter, which fuses the region
// with the statement after it. Only such answers pay for the two parses.
func keepsTerminator(answer, fitted string, opts *formatter.PrintOptions) bool {
	trimmed := strings.TrimRight(answer, " \t\r\n")
	if strings.HasSuffix(trimmed, ";") || !strings.Contains(trimmed[strings.LastIndexByte(trimmed, '\n')+1:], ";") {
		return true
	}

	return !terminated(answer, opts) || terminated(fitted, opts)
}

// terminated reports whether another statement may follow text, which
// holds when its last statement ends with a semicolon.
func terminated(text string, opts *formatter.PrintOptions) bool {
	_, err := formatter.Format(text+"\nSELECT 1", opts)

	return err == nil
}

// wholeFormatBytes caps the query Check formats whole. Formatting parses
// the whole query, about 1.7 s for 240 KiB in the test VM; past the cap
// only the statements the answer changes are formatted.
const wholeFormatBytes = 128 << 10

// formatWhole formats a whole query; ok is false when it does not parse.
func formatWhole(doc string, opts *formatter.PrintOptions) (text string, ok bool) {
	if len(doc) >= releaseBytes {
		releaseParses()
	}

	f, err := formatter.Format(doc, opts)
	if err != nil {
		return "", false
	}

	return fitFormatted(doc, f), true
}

// replacesAll reports whether e replaces the whole snapshot but for the
// blank space and semicolons around its target: a document answer, a
// selection or statement that is the whole query, or an insert into an
// empty one.
func (p Prompt) replacesAll(e Edit) bool {
	blank := func(s string) bool { return strings.Trim(s, " \t\r\n;") == "" }

	return blank(p.doc[:e.Target.Start]) && blank(p.doc[e.Target.End:])
}

// regionPair is a part of the snapshot and its counterpart in the answer.
type regionPair struct{ before, after Span }

// maxRegions caps the regions checked one by one; past it the answer is
// checked whole.
const maxRegions = 64

// changedRegions are the parts of the snapshot the answer doc changes,
// each widened to whole lines and the statements it touches so it
// parses on its own, with their counterparts in doc. They come from the
// line diff, so a change at each end of the query is two small regions,
// not one that spans it. Without the statements the whole snapshot is
// one region.
func (p Prompt) changedRegions(doc string) []regionPair {
	whole := []regionPair{{Span{0, len(p.doc)}, Span{0, len(doc)}}}
	if len(p.statements) == 0 {
		return whole
	}

	a, b := splitLines(p.doc), splitLines(doc)

	hunks := diffLines(normLines(a), normLines(b))
	if len(hunks) == 0 {
		return nil
	}

	aOff, bOff := lineOffsets(a), lineOffsets(b)
	stmtLines := p.statementLines(aOff)

	// Widen each hunk to the statements on its lines, then merge the
	// regions that overlap, keeping the hunks each one holds.
	type region struct{ r0, r1, h0, h1 int } // lines [r0, r1), hunks [h0, h1)

	var regs []region

	for i, h := range hunks {
		r0, r1 := widenLines(h.A0, h.A1, stmtLines)

		if n := len(regs); n > 0 && r0 < regs[n-1].r1 || n > 0 && r0 == regs[n-1].r1 && h.A0 == h.A1 && h.A0 == r0 {
			last := &regs[n-1]
			last.r1, last.h1 = max(last.r1, r1), i+1
			last.r0 = min(last.r0, r0)

			continue
		}

		regs = append(regs, region{r0, r1, i, i + 1})
	}

	if len(regs) > maxRegions {
		return whole
	}

	out := make([]regionPair, 0, len(regs))
	shift := 0 // answer lines minus snapshot lines, before the region

	for _, rg := range regs {
		inside := 0
		for _, h := range hunks[rg.h0:rg.h1] {
			inside += (h.B1 - h.B0) - (h.A1 - h.A0)
		}

		out = append(out, regionPair{
			before: Span{aOff[rg.r0], aOff[rg.r1]},
			after:  Span{bOff[rg.r0+shift], bOff[rg.r1+shift+inside]},
		})
		shift += inside
	}

	return out
}

// lineOffsets are the byte offsets where each line starts, plus the end.
func lineOffsets(lines []string) []int {
	out := make([]int, len(lines)+1)
	for i, l := range lines {
		out[i+1] = out[i] + len(l)
	}

	return out
}

// statementLines are the line ranges [first, last+1) of the statements.
func (p Prompt) statementLines(off []int) [][2]int {
	line := func(b int) int {
		i, _ := slices.BinarySearch(off, b+1)

		return max(i-1, 0)
	}

	out := make([][2]int, 0, len(p.statements))
	for _, st := range p.statements {
		out = append(out, [2]int{line(st.Start), line(max(st.End-1, st.Start)) + 1})
	}

	return out
}

// widenLines widens lines [r0, r1) to the statements on them; an empty
// range (lines inserted before line r0) takes the statements on either
// side, since the insertion may belong to either.
func widenLines(r0, r1 int, stmts [][2]int) (int, int) {
	for {
		w0, w1 := r0, r1

		for _, s := range stmts {
			touches := s[0] < r1 && r0 < s[1]
			if r0 == r1 {
				touches = s[0] <= r0 && r0 <= s[1]
			}

			if touches {
				w0, w1 = min(w0, s[0]), max(w1, s[1])
			}
		}

		if w0 == r0 && w1 == r1 {
			return r0, r1
		}

		r0, r1 = w0, w1
	}
}

// fitFormatted gives formatted text the ending of the text it formats:
// the formatter adds a final newline and drops a lone statement's
// semicolon, and either would change text outside the requested edit.
func fitFormatted(orig, formatted string) string {
	out := formatted
	if !strings.HasSuffix(orig, "\n") {
		out = strings.TrimRight(out, "\n")
	}

	if strings.HasSuffix(strings.TrimRight(orig, " \t\r\n"), ";") {
		body := strings.TrimRight(out, " \t\r\n")
		if !strings.HasSuffix(body, ";") {
			out = body + ";" + out[len(body):]
		}
	}

	return out
}

func (s Span) contains(o Span) bool { return s.Start <= o.Start && o.End <= s.End }

// parseMessage keeps the parser's message line, without the formatter's
// call-chain prefixes.
func parseMessage(err error) string {
	msg, _, _ := strings.Cut(err.Error(), "\n")
	for _, p := range []string{"Format: ", "ParseScript: "} {
		msg = strings.TrimPrefix(msg, p)
	}

	return strings.TrimSpace(msg)
}

// releaseBytes is the input size from which Check frees the first parse
// before the second. Below it, both trees fit in the parser's WASM
// memory as it is; from about 128 KiB of text the second parse would
// grow that memory by about 43 MiB, which it never gives back
// (TestCheckMemory).
const releaseBytes = 64 << 10

// releaseWait bounds the wait for the parse tree's finalizers.
const releaseWait = time.Second

// releaseParses frees the parse trees nothing references any more.
// go-googlesql frees a tree's WASM memory only from the finalizers of
// its Go handles, which run after a GC, and exports no way to free it
// sooner. A GC queues them; a sentinel finalizer queued in the same
// cycle runs on the same finalizer goroutine, so waiting for it waits
// for the tree's finalizers in practice (Go does not promise an order).
// releaseSentinel is >= 32 bytes so it never lands in Go's tiny-object
// allocator (< 16 bytes), which could delay finalization behind unrelated
// tiny allocations.
type releaseSentinel struct {
	_ [32]byte
}

func releaseParses() {
	done := make(chan struct{})

	sentinel := new(releaseSentinel)
	runtime.SetFinalizer(sentinel, func(*releaseSentinel) { close(done) })
	sentinel = nil //nolint:ineffassign,wastedassign // drops the last reference before the GC

	runtime.GC()
	runtime.GC()

	select {
	case <-done:
	case <-time.After(releaseWait):
	}
}
