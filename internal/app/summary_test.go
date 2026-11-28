package app

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/store"
)

// SummaryPrefix reads a bounded prefix of the SQL, however long it is
// (queries may be 16 MiB), and matches Summary under the bound.
func TestSummaryPrefix(t *testing.T) {
	const n = 256

	huge := strings.Repeat("SELECT a,\n\tb ", (store.MaxQueryBytes/12)+1) // past the 16 MiB query limit

	got := SummaryPrefix(huge, n)
	if len(got) != n || !strings.HasPrefix(JobRow{SQL: huge}.Summary(), got) {
		t.Errorf("16 MiB query: %d bytes, want the first %d bytes of its summary", len(got), n)
	}

	// Past the 16n scan bound nothing is read: whitespace, then text.
	if got := SummaryPrefix(strings.Repeat(" ", 16*n)+"SELECT 1", n); got != "" {
		t.Errorf("text past the scan bound was read: %q", got)
	}

	// Control just under the scan bound: the text is read.
	if got := SummaryPrefix(strings.Repeat(" ", 16*n-9)+"SELECT 1", n); got != "SELECT 1" {
		t.Errorf("text under the scan bound = %q, want SELECT 1", got)
	}

	// Under the output bound: the whole summary.
	short := "select a, b\n  from t\n where x = 1"
	if got := SummaryPrefix(short, n); got != (JobRow{SQL: short}).Summary() {
		t.Errorf("short query = %q", got)
	}

	// A cut inside a multibyte rune moves back to its start.
	if got := SummaryPrefix(strings.Repeat("a", n-1)+"é", n); got != strings.Repeat("a", n-1) {
		t.Errorf("multibyte cut: %d bytes", len(got))
	}
}
