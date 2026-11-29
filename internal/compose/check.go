package compose

import (
	"runtime"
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
}

// Check parses the statement the edit touches, before and after, and
// formats a statement or document answer when the original was already
// formatted. A statement that did not parse before is not checked, so
// the check never blocks work on a draft. Template tags go through
// bqlang's template support. opts are the query's print options (nil for
// the defaults); format is the format_result setting.
//
// The formatter runs bqlang's parser, which can take a while on a first
// call, so Check never runs on the main thread.
func Check(p Prompt, e Edit, scope Scope, opts *formatter.PrintOptions, format bool) Checked {
	out := Checked{Edit: e}

	region := p.statement
	if scope == ScopeDocument || region.Empty() || !region.contains(e.Target) {
		region = Span{0, len(p.doc)}
	}

	before := p.doc[region.Start:region.End]
	after := p.doc[region.Start:e.Target.Start] + e.Text + p.doc[e.Target.End:region.End]

	// Large inputs parse only after the last parse's memory is free, so
	// two trees never need the parser's memory at once.
	large := len(before)+len(after) >= releaseBytes
	if large {
		releaseParses()
	}

	fmtBefore, errBefore := formatter.Format(before, opts)
	if errBefore != nil {
		return out
	}

	if large {
		releaseParses()
	}

	fmtAfter, errAfter := formatter.Format(after, opts)
	if errAfter != nil {
		out.ParseError = parseMessage(errAfter)

		return out
	}

	if !format || trimEnd(fmtBefore) != trimEnd(before) {
		return out
	}

	switch scope {
	case ScopeStatement:
		if region == p.statement {
			if text := trimEnd(fmtAfter); text != e.Text {
				out.Edit.Text, out.Formatted = text, true
			}
		}
	case ScopeDocument:
		text := fmtAfter
		if !strings.HasSuffix(p.doc, "\n") {
			text = strings.TrimSuffix(text, "\n")
		}

		if text != e.Text {
			out.Edit.Text, out.Formatted = text, true
		}
	default:
		// A fragment rarely parses alone; it stays as written.
	}

	return out
}

func (s Span) contains(o Span) bool { return s.Start <= o.Start && o.End <= s.End }

// trimEnd drops what the formatter adds or removes at the end of a
// single statement: trailing space and its semicolon.
func trimEnd(s string) string { return strings.TrimRight(s, " \t\r\n;") }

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
func releaseParses() {
	done := make(chan struct{})

	sentinel := new([16]byte)
	runtime.SetFinalizer(sentinel, func(*[16]byte) { close(done) })
	sentinel = nil //nolint:ineffassign,wastedassign // drops the last reference before the GC

	runtime.GC()

	select {
	case <-done:
	case <-time.After(releaseWait):
	}
}
