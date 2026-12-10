package appkit

import (
	"strings"
	"testing"
)

func TestClipFitTextNegativeLimitPanics(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("ClipFitText panicked on negative limit: %v", r)
		}
	}()

	got := ClipFitText("abc", -1)
	if got != "" {
		t.Fatalf("ClipFitText(\"abc\", -1) = %q, want \"\"", got)
	}
}

func TestFitWidthsNegativeTextBytesPanics(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("FitWidths panicked when FitLimits.TextBytes < 0: %v", r)
		}
	}()

	cols := []FitColumn{{
		Header: "col",
		Texts:  []FitCell{{Text: "hello"}},
	}}
	_ = FitWidths(cols, func(c FitCell) float64 {
		return float64(len(c.Text)) * 7
	}, nil, FitLimits{TextBytes: -1})
}

func TestClipFitTextContinuationBytesOverTruncatesToZero(t *testing.T) {
	// Raw binary or malformed UTF-8 (300 continuation bytes) renders in AppKit as
	// 300 U+FFFD replacement glyphs via nsString, yet ClipFitText walks n all the
	// way back to 0 instead of clipping at most utf8.UTFMax-1 (3) trailing bytes.
	in := strings.Repeat("\x80", 300)
	got := ClipFitText(in, 256)
	if len(got) < 253 {
		t.Fatalf("ClipFitText(300x0x80, 256) returned len=%d (%q), want >= 253 bytes", len(got), got)
	}
}
