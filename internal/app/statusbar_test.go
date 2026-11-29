package app

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestStatusLineLifetimes(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		level StatusLevel
		life  time.Duration // 0: until replaced
	}{
		{StatusInfo, InfoLifetime},
		{StatusWarning, WarningLifetime},
		{StatusError, WarningLifetime},
		{StatusProgress, 0},
	}

	for _, tt := range tests {
		var l StatusLine

		l.Post(NewStatus(tt.level, "m"), t0)

		if tt.life == 0 {
			if _, ok := l.Current(t0.Add(time.Hour)); !ok {
				t.Errorf("level %d: gone after an hour, want until replaced", tt.level)
			}

			if _, ok := l.Deadline(); ok {
				t.Errorf("level %d: has a deadline", tt.level)
			}

			continue
		}

		if m, ok := l.Current(t0.Add(tt.life - time.Millisecond)); !ok || m.Text != "m" {
			t.Errorf("level %d: just before %v got %q %v, want shown", tt.level, tt.life, m.Text, ok)
		}

		if _, ok := l.Current(t0.Add(tt.life)); ok {
			t.Errorf("level %d: still shown at %v", tt.level, tt.life)
		}

		if d, ok := l.Deadline(); !ok || !d.Equal(t0.Add(tt.life)) {
			t.Errorf("level %d: deadline %v %v, want %v", tt.level, d, ok, t0.Add(tt.life))
		}
	}
}

func TestStatusLineReplace(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

	var l StatusLine

	if _, ok := l.Current(t0); ok {
		t.Fatal("an empty line shows a message")
	}

	l.Post(NewStatus(StatusProgress, "Exporting…"), t0)
	l.Post(NewStatus(StatusInfo, "Exported."), t0.Add(time.Second))

	if m, _ := l.Current(t0.Add(2 * time.Second)); m.Text != "Exported." {
		t.Errorf("shown %q, want the newest post", m.Text)
	}

	// A re-post restarts the lifetime.
	l.Post(NewStatus(StatusInfo, "Exported."), t0.Add(8*time.Second))

	if _, ok := l.Current(t0.Add(15 * time.Second)); !ok {
		t.Error("a re-posted message expired on the first post's deadline")
	}

	if l.Retract("Exporting…") {
		t.Error("retracted a message that is not shown")
	}

	if !l.Retract("Exported.") {
		t.Error("did not retract the shown message")
	}

	if _, ok := l.Current(t0.Add(9 * time.Second)); ok {
		t.Error("shown after Retract")
	}

	l.Post(NewStatus(StatusInfo, "Saved."), t0)
	l.Clear()

	if _, ok := l.Current(t0); ok {
		t.Error("shown after Clear")
	}

	if l.Posted() != 4 {
		t.Errorf("posted %d, want 4", l.Posted())
	}
}

func TestStatusLineRecent(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

	for _, n := range []int{StatusRecent, StatusRecent + 1} {
		var l StatusLine

		for i := range n {
			l.Post(NewStatus(StatusInfo, strings.Repeat("x", i+1)), t0)
		}

		got := l.Recent()
		if len(got) != StatusRecent {
			t.Fatalf("%d posts: kept %d, want %d", n, len(got), StatusRecent)
		}

		// Oldest first; past the bound the first post is dropped.
		first := n - StatusRecent + 1
		if len(got[0].Text) != first || len(got[StatusRecent-1].Text) != n {
			t.Errorf("%d posts: kept %d…%d chars, want %d…%d", n, len(got[0].Text), len(got[StatusRecent-1].Text), first, n)
		}
	}
}

func TestNewStatusBounds(t *testing.T) {
	exact := strings.Repeat("a", MaxStatusText)
	if got := NewStatus(StatusInfo, exact).Text; got != exact {
		t.Errorf("a %d-byte message was cut to %d bytes", MaxStatusText, len(got))
	}

	over := NewStatus(StatusInfo, exact+"b").Text
	if len(over) > MaxStatusText || !strings.HasSuffix(over, "…") {
		t.Errorf("a %d-byte message gave %d bytes %q…", MaxStatusText+1, len(over), over[len(over)-8:])
	}

	// A three-byte rune across the cut is dropped whole.
	straddle := NewStatus(StatusInfo, strings.Repeat("a", MaxStatusText-4)+"€€€").Text
	if !utf8.ValidString(straddle) || len(straddle) > MaxStatusText {
		t.Errorf("cut in a rune: %q (%d bytes)", straddle[len(straddle)-8:], len(straddle))
	}

	huge := NewStatus(StatusWarning, strings.Repeat("z", 1<<20)).Text
	if len(huge) > MaxStatusText {
		t.Errorf("a 1 MiB message gave %d bytes", len(huge))
	}

	if got := NewStatus(StatusInfo, "a\nb\r\nc\td\u2028e\u2029f\u0085g\vh\fi\x00j").Text; got != "a b  c d e f g h i j" {
		t.Errorf("one line: %q", got)
	}
}

func TestProblemSummary(t *testing.T) {
	if got := Explain(errors.New("no such project: x")).Summary(); got != "no such project: x" {
		t.Errorf("generic problem summary %q, want its detail", got)
	}

	if got := (Problem{Title: "Permission denied", Detail: "403"}).Summary(); got != "Permission denied" {
		t.Errorf("titled problem summary %q", got)
	}
}
