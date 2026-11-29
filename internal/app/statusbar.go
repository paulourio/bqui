package app

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// StatusLevel says how a status bar message is drawn and how long it
// stays.
type StatusLevel int

// Status levels.
const (
	// StatusInfo is an outcome or a note: it fades after InfoLifetime.
	StatusInfo StatusLevel = iota
	// StatusProgress is work under way; it stays until the outcome
	// replaces it, so only work that always posts an outcome uses it.
	StatusProgress
	// StatusWarning is something to fix: it stays for WarningLifetime.
	StatusWarning
	// StatusError points at an app error shown in full elsewhere (the
	// results banner); it stays for WarningLifetime.
	StatusError
)

// Status message lifetimes.
const (
	InfoLifetime    = 10 * time.Second
	WarningLifetime = 30 * time.Second
)

// Status bar bounds.
const (
	// MaxStatusText caps a message's bytes; the bar shows one line.
	MaxStatusText = 512
	// StatusRecent is how many posted messages the line keeps.
	StatusRecent = 16
)

// StatusMessage is one status bar message. Build it with NewStatus, which
// keeps it to one bounded line.
type StatusMessage struct {
	Text  string
	Level StatusLevel
}

// NewStatus builds a message, collapsed to one line and cut at
// MaxStatusText bytes.
func NewStatus(level StatusLevel, text string) StatusMessage {
	return StatusMessage{Text: oneLine(text, MaxStatusText), Level: level}
}

// Lifetime is how long the message shows; zero means until replaced.
func (m StatusMessage) Lifetime() time.Duration {
	switch m.Level {
	case StatusInfo:
		return InfoLifetime
	case StatusWarning, StatusError:
		return WarningLifetime
	case StatusProgress:
	}

	return 0
}

// StatusLine is the status bar's message state: the message shown, when
// it expires, and the last StatusRecent messages posted. The newest post
// always replaces the shown message. It is not safe for concurrent use.
type StatusLine struct {
	cur    StatusMessage
	shown  bool
	until  time.Time // zero: until replaced
	posted uint64
	recent [StatusRecent]StatusMessage
}

// Post shows m from now on; posting the same message again restarts its
// lifetime.
func (l *StatusLine) Post(m StatusMessage, now time.Time) {
	l.cur, l.shown = m, true
	l.until = time.Time{}

	if d := m.Lifetime(); d > 0 {
		l.until = now.Add(d)
	}

	l.recent[l.posted%StatusRecent] = m
	l.posted++
}

// Clear removes the shown message (an error shown elsewhere replaced it).
func (l *StatusLine) Clear() { l.cur, l.shown, l.until = StatusMessage{}, false, time.Time{} }

// Retract removes the shown message if its text is text (a hint that
// no longer applies), and reports whether it did.
func (l *StatusLine) Retract(text string) bool {
	if !l.shown || l.cur.Text != text {
		return false
	}

	l.Clear()

	return true
}

// Current returns the message shown at now; false once it expired or
// when there is none.
func (l *StatusLine) Current(now time.Time) (StatusMessage, bool) {
	if !l.shown || !l.until.IsZero() && !now.Before(l.until) {
		return StatusMessage{}, false
	}

	return l.cur, true
}

// Deadline returns when the shown message expires; false when it stays
// until replaced, or nothing is shown.
func (l *StatusLine) Deadline() (time.Time, bool) {
	return l.until, l.shown && !l.until.IsZero()
}

// Posted counts the messages posted so far.
func (l *StatusLine) Posted() uint64 { return l.posted }

// Recent returns the last StatusRecent messages posted, oldest first.
func (l *StatusLine) Recent() []StatusMessage {
	n := min(l.posted, StatusRecent)
	out := make([]StatusMessage, 0, n)

	for i := l.posted - n; i < l.posted; i++ {
		out = append(out, l.recent[i%StatusRecent])
	}

	return out
}

// oneLine turns line and paragraph separators, tabs and other control
// characters into spaces and cuts s to at most limit bytes on a rune
// boundary, ending a cut with "…".
func oneLine(s string, limit int) string {
	if len(s) > 4*limit { // the cut below never needs more
		s = s[:4*limit]
	}

	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}

		return r
	}, s)

	if len(s) <= limit {
		return s
	}

	const ellipsis = "…"

	cut := limit - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}

	return s[:cut] + ellipsis
}
