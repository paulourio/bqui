package acp

import (
	"strings"
	"sync"
	"unicode/utf8"
)

// cleanText makes agent text safe to show and apply: CRLF and lone CR
// become LF, and control characters other than tab and newline, invalid
// UTF-8 and NUL are removed.
func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")

	return strings.Map(func(r rune) rune {
		switch {
		case r == '\r':
			return '\n'
		case r == '\t' || r == '\n':
			return r
		case r == utf8.RuneError, r < 0x20, r == 0x7f, r >= 0x80 && r < 0xa0:
			return -1
		default:
			return r
		}
	}, s)
}

// ring keeps the last size bytes written to it, for the stderr tail.
type ring struct {
	mu   sync.Mutex
	buf  []byte
	size int
	cut  bool // bytes were dropped from the front
}

func newRing(size int) *ring { return &ring{size: size} }

func (r *ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := len(p)
	if len(p) >= r.size {
		p = p[len(p)-r.size:]
		r.buf = r.buf[:0]
		r.cut = true
	}

	if over := len(r.buf) + len(p) - r.size; over > 0 {
		r.buf = append(r.buf[:0], r.buf[over:]...)
		r.cut = true
	}

	r.buf = append(r.buf, p...)

	return n, nil
}

// tail returns up to n last complete lines, cleaned. A first line cut by
// the ring is left out.
func (r *ring) tail(n int) []string {
	r.mu.Lock()
	s := string(r.buf)
	cut := r.cut
	r.mu.Unlock()

	lines := strings.Split(strings.TrimRight(cleanText(s), "\n"), "\n")
	if cut && len(lines) > 0 {
		lines = lines[1:]
	}

	if len(lines) == 0 || len(lines) == 1 && lines[0] == "" {
		return nil
	}

	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}

	return lines
}
