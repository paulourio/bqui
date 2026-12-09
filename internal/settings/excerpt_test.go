package settings

import (
	"strings"
	"testing"
)

func TestExcerpt(t *testing.T) {
	long := strings.Repeat("word ", 60)

	tests := []struct {
		name    string
		text    string
		limit   int
		want    string
		wantCut bool
	}{
		{name: "short text is unchanged", text: "Tab size.", limit: 40, want: "Tab size.", wantCut: false},
		{name: "exact limit is unchanged", text: "abcde", limit: 5, want: "abcde", wantCut: false},
		{name: "zero limit keeps the text", text: "abc", limit: 0, want: "abc", wantCut: false},
		{
			name: "cut after a sentence", text: "First sentence here. Second part continues on and on.", limit: 30,
			want: "First sentence here.", wantCut: true,
		},
		{
			name: "early sentence end is not used", text: "Hi. one two three four five six", limit: 15,
			want: "Hi. one two…", wantCut: true,
		},
		{name: "cut at a word break", text: "one two three four five", limit: 15, want: "one two three…", wantCut: true},
		{
			name: "no break in the last third cuts at the limit", text: "abcdefghijklmnop qrs", limit: 6,
			want: "abcdef…", wantCut: true,
		},
		{name: "runes are counted, not bytes", text: "héllo wörld again", limit: 11, want: "héllo wörld…", wantCut: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, cut := Excerpt(tt.text, tt.limit)
			if got != tt.want || cut != tt.wantCut {
				t.Fatalf("Excerpt(%q, %d) = %q, %v; want %q, %v", tt.text, tt.limit, got, cut, tt.want, tt.wantCut)
			}
		})
	}

	got, cut := Excerpt(long, 40)
	if !cut {
		t.Fatalf("long text not cut")
	}

	if !strings.HasSuffix(got, "word…") || len([]rune(got)) > 41 {
		t.Fatalf("long text cut badly: %q", got)
	}
}
